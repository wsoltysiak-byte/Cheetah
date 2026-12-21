// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package microsandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const sandboxReadyTimeout = 30 * time.Second

type Runtime interface {
	IsAvailable(ctx context.Context) bool
	CreateSandbox(ctx context.Context, spec SandboxSpec) error
	// ExecStep must consume or copy the environment before returning. The
	// caller releases its copy immediately, even if the exec is still running.
	ExecStep(ctx context.Context, spec ExecSpec) (ExecHandle, error)
	StopSandbox(ctx context.Context, name string) error
	RemoveSandbox(ctx context.Context, name string) error
}

// ExecHandle methods may be called concurrently. Kill is idempotent and reaps
// the client; the caller is responsible for closing the output reader.
type ExecHandle interface {
	Output() io.ReadCloser
	Wait(ctx context.Context) (int, error)
	Kill() error
}

type SandboxSpec struct {
	Name           string
	Image          string
	CPUs           int
	MemoryMB       int
	PullPolicy     string
	EgressPolicy   EgressPolicy
	EgressAllow    []string
	HostWorkspace  string
	GuestWorkspace string
	Snapshot       string
}

type ExecSpec struct {
	Name           string
	WorkDir        string
	GuestWorkspace string
	Env            []string
	SecretEnv      []string
	Command        []string
}

// CLIRuntime uses the local Microsandbox v0.8.7 CLI, without a host shell or SDK.
type CLIRuntime struct {
	Binary string
}

func (r CLIRuntime) IsAvailable(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if _, err := exec.LookPath(r.Binary); err != nil {
		return false
	}
	switch {
	case runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"):
		kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
		if err != nil {
			return false
		}
		_ = kvm.Close()
		return true
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		out, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "kern.hv_support").Output()
		return err == nil && strings.TrimSpace(string(out)) == "1"
	default:
		return false
	}
}

func (CLIRuntime) BuildCreateArgs(spec SandboxSpec) []string {
	args := []string{"create", "--name", spec.Name, "--cpus", strconv.Itoa(spec.CPUs), "--memory", strconv.Itoa(spec.MemoryMB)}
	switch spec.EgressPolicy {
	case EgressPublic:
		args = append(args, "--net", "public")
	case EgressAllowlist:
		args = append(args, "--net-default-egress", "deny", "--net-default-ingress", "deny", "--net-rule", "allow@dns")
		for _, entry := range spec.EgressAllow {
			host, port, hasPort := strings.Cut(entry, ":")
			rule := "allow@domain=" + host
			if hasPort {
				rule += ":tcp:" + port
			}
			args = append(args, "--net-rule", rule)
		}
	default:
		args = append(args, "--no-net")
	}
	args = append(args, "-v", spec.HostWorkspace+":"+spec.GuestWorkspace)
	if spec.Snapshot != "" {
		// Start a clean guest rather than resuming any captured exec or RAM.
		// The pinned CLI does not accept a positional image with --from-snapshot.
		return append(args, "--disk-only", "--from-snapshot", spec.Snapshot)
	}
	return append(args, "--pull", spec.PullPolicy, "--", spec.Image)
}

func (CLIRuntime) BuildExecArgs(spec ExecSpec) []string {
	workDir := spec.WorkDir
	if spec.GuestWorkspace != "" {
		workDir = spec.GuestWorkspace
	}
	args := []string{"exec", spec.Name, "-w", workDir, "--stream"}
	if len(spec.SecretEnv) == 0 {
		args = append(args, "--no-stdin")
	}
	for _, env := range spec.Env {
		args = append(args, "-e", env)
	}
	args = append(args, "--")
	if spec.GuestWorkspace != "" && workDir != spec.WorkDir {
		// The runner's working directory may be a new subdirectory of the
		// mount. msb requires -w to exist even before the command starts.
		args = append(args, "/bin/sh", "-ec", `dir=$1; shift; /bin/mkdir -p -- "$dir"; cd -- "$dir"; exec "$@"`, "sh", spec.WorkDir)
	}
	if len(spec.SecretEnv) != 0 {
		// Read the launcher over the exec's stdin instead of passing secrets
		// in host argv, in the VM's configuration, or in a workspace file.
		args = append(args, "/bin/sh", "-es", "--")
	}
	return append(args, spec.Command...)
}

func (r CLIRuntime) command(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, r.Binary, append([]string{"--local"}, args...)...)
}

func (r CLIRuntime) CreateSandbox(ctx context.Context, spec SandboxSpec) error {
	if err := r.run(ctx, nil, r.BuildCreateArgs(spec)...); err != nil {
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, sandboxReadyTimeout)
	defer cancel()
	return r.run(readyCtx, nil, "ping", spec.Name)
}

func (r CLIRuntime) StopSandbox(ctx context.Context, name string) error {
	return r.run(ctx, []string{
		"sandbox not found: " + name,
		"sandbox " + name + " is not running",
		"sandbox '" + name + "' is not running",
		"sandbox " + name + " is already stopped",
		"sandbox '" + name + "' is already stopped",
	}, "stop", "-t", "10", name)
}

func (r CLIRuntime) RemoveSandbox(ctx context.Context, name string) error {
	return r.run(ctx, []string{"sandbox not found: " + name}, "rm", "-f", name)
}

func (r CLIRuntime) run(ctx context.Context, idempotent []string, args ...string) error {
	out, err := r.command(ctx, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	diagnostic := strings.TrimSpace(string(out))
	if _, isExit := errors.AsType[*exec.ExitError](err); isExit {
		lower := strings.ToLower(diagnostic)
		for _, message := range idempotent {
			if strings.Contains(lower, message) {
				return nil
			}
		}
	}
	return fmt.Errorf("msb %s: %w: %s", args[0], err, diagnostic)
}

func (r CLIRuntime) ExecStep(ctx context.Context, spec ExecSpec) (ExecHandle, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	args := r.BuildExecArgs(spec)
	cmd := r.command(ctx, args...)
	// os/exec copies argv through Start. Do not retain step environment in
	// either argument slice while the child runs.
	defer clear(args)
	defer clear(cmd.Args[1:])

	input := &secretInput{}
	if len(spec.SecretEnv) != 0 {
		input.data = secretScript(spec.SecretEnv)
		cmd.Stdin = input
	}
	// Own the pipe instead of using StdoutPipe: Wait must reap the client
	// independently of the log reader and without truncating unread output.
	reader, writer, err := os.Pipe()
	if err != nil {
		cancel(nil)
		clear(input.data)
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		cancel(nil)
		clear(input.data)
		_ = reader.Close()
		return nil, fmt.Errorf("start msb exec: %w", err)
	}

	h := &cliExec{output: reader, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(h.done)
		defer cancel(nil)
		err := cmd.Wait()
		clear(input.data)
		h.code = cmd.ProcessState.ExitCode()
		if err != nil {
			var exit *exec.ExitError
			switch {
			case ctx.Err() != nil:
				h.err = ctx.Err()
			case !errors.As(err, &exit):
				h.err = err
			}
		}
	}()
	return h, nil
}

type cliExec struct {
	output *os.File
	cancel context.CancelCauseFunc
	done   chan struct{}
	code   int
	err    error
}

func (h *cliExec) Output() io.ReadCloser { return h.output }

func (h *cliExec) Wait(ctx context.Context) (int, error) {
	select {
	case <-h.done:
		return h.code, h.err
	case <-ctx.Done():
		_ = h.Kill()
		return h.code, ctx.Err()
	}
}

func (h *cliExec) Kill() error {
	// Disconnecting the pinned CLI's attached exec releases its relay session
	// and agentd kills that session's process group, not other exec sessions.
	h.cancel(nil)
	<-h.done
	return nil
}

// Unset each byte after it has been copied to the CLI's stdin pipe.
type secretInput struct{ data []byte }

func (s *secretInput) Read(dst []byte) (int, error) {
	if len(s.data) == 0 {
		return 0, io.EOF
	}
	n := copy(dst, s.data)
	clear(s.data[:n])
	s.data = s.data[n:]
	return n, nil
}

func (s *secretInput) WriteTo(dst io.Writer) (int64, error) {
	n, err := dst.Write(s.data)
	clear(s.data)
	s.data = nil
	return int64(n), err
}

func secretScript(env []string) []byte {
	const escapedQuote = `'\''`
	var size int
	for _, entry := range env {
		size += len("export ''\n") + len(entry) + (len(escapedQuote)-1)*strings.Count(entry, "'")
	}
	data := make([]byte, 0, size+len("exec \"$@\"\n"))
	for _, entry := range env {
		data = append(data, "export '"...)
		for _, b := range []byte(entry) {
			if b == '\'' {
				data = append(data, escapedQuote...)
			} else {
				data = append(data, b)
			}
		}
		data = append(data, '\'', '\n')
	}
	return append(data, "exec \"$@\"\n"...)
}
