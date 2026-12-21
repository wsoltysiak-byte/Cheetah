// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package local

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/agent"
	agent_rpc "github.com/wsoltysiak-byte/cheetah/v3/agent/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/local"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	server_rpc "github.com/wsoltysiak-byte/cheetah/v3/server/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/version"
	"google.golang.org/grpc/metadata"
)

// fixtureBackend reuses Cheetah's local workflow, process, and log lifecycle.
// It runs commands under host sh rather than Docker images, replaces plugin-git
// with an offline clone of the fixed fixture, and gives B and C separate caches
// unless the tests provide a shared build cache.
type fixtureBackend struct {
	types.Backend
	fixturePath  string
	commit       string
	cacheB       string
	cacheC       string
	goBuildCache string
}

func newBackend(ctx context.Context, dir, fixturePath, commit, goBuildCache string) (*fixtureBackend, *types.BackendInfo, error) {
	for _, command := range []string{"sh", "go"} {
		if _, err := exec.LookPath(command); err != nil {
			return nil, nil, fmt.Errorf("local benchmark requires %s: %w", command, err)
		}
	}
	backend := &fixtureBackend{
		Backend: local.New(), fixturePath: fixturePath, commit: commit,
		cacheB: filepath.Join(dir, "cache-b"), cacheC: filepath.Join(dir, "cache-c"),
		goBuildCache: goBuildCache,
	}
	caches := []string{"mod"}
	if goBuildCache == "" {
		caches = append(caches, "build")
	}
	for _, base := range []string{backend.cacheB, backend.cacheC} {
		for _, cache := range caches {
			if err := os.MkdirAll(filepath.Join(base, cache), 0o700); err != nil {
				return nil, nil, fmt.Errorf("create benchmark Go cache: %w", err)
			}
		}
	}
	cmd := &cli.Command{Flags: []cli.Flag{
		&cli.StringFlag{Name: "backend-local-temp-dir", Value: dir},
		&cli.BoolFlag{Name: "backend-local-isolated-home", Value: true},
	}}
	info, err := backend.Load(context.WithValue(ctx, types.CliCommand, cmd))
	if err != nil {
		return nil, nil, err
	}
	return backend, info, nil
}

func (b *fixtureBackend) StartStep(ctx context.Context, step *types.Step, taskID string) error {
	// Preserve authored metadata and commands for the runner and trace events.
	// Only BENCH_FAIL may reach the shell from a caller's pipeline variables.
	localStep := *step
	localStep.Image = "sh"
	repo := step.Environment["CI_REPO_NAME"]
	var goCache string
	switch repo {
	case "a":
	case "b":
		goCache = b.cacheB
	case "c", "c-fail":
		goCache = b.cacheC
	default:
		return fmt.Errorf("refusing local benchmark step for unknown fixture %q", repo)
	}

	switch step.Type {
	case types.StepTypeClone:
		localStep.Type = types.StepTypeCommands
		localStep.Environment = map[string]string{
			"BENCH_CLONE_SOURCE": b.fixturePath, "BENCH_CLONE_COMMIT": b.commit,
			"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull,
		}
		localStep.Commands = []string{
			`git clone --no-hardlinks --no-checkout -- "$BENCH_CLONE_SOURCE" .`,
			`git checkout --detach "$BENCH_CLONE_COMMIT"`,
		}
	case types.StepTypeCommands:
		localStep.Environment = nil
		if goCache != "" {
			buildCache := b.goBuildCache
			if buildCache == "" {
				buildCache = filepath.Join(goCache, "build")
			}
			localStep.Environment = map[string]string{
				"GOCACHE": buildCache, "GOMODCACHE": filepath.Join(goCache, "mod"),
				"GOENV": "off", "GOFLAGS": "", "GOWORK": "off", "GOTOOLCHAIN": "local",
				"GOPROXY": "off", "GOSUMDB": "off", "BENCH_FAIL": step.Environment["BENCH_FAIL"],
			}
		}
	default:
		return fmt.Errorf("unsupported local benchmark step type %q", step.Type)
	}
	return b.Backend.StartStep(ctx, &localStep, taskID)
}

func startAgent(ctx context.Context, db store.Store, dir, fixturePath, commit, goBuildCache string, capacity int) (_ func() error, err error) {
	const (
		minKeepalive     = 30 * time.Second
		keepaliveTimeout = 15 * time.Second
		authRefreshEvery = 30 * time.Minute
	)
	backend, info, err := newBackend(ctx, dir, fixturePath, commit, goBuildCache)
	if err != nil {
		return nil, err
	}
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for benchmark gRPC: %w", err)
	}

	// Keep the server available while canceled workflows finish their final
	// cleanup RPCs, even if the benchmark's caller canceled its context.
	grpcCtx, stopGRPC := context.WithCancelCause(context.WithoutCancel(ctx))
	grpcDone := make(chan error, 1)
	cfg := server_rpc.ServeConfig{
		Listener: listener, Store: db, Scheduler: server.Config.Services.Scheduler,
		Logger: server.Config.Services.Logs, JWTSecret: server.Config.Server.JWTSecret,
		AgentToken: server.Config.Server.AgentToken, KeepaliveMinTime: minKeepalive,
		Registerer: prometheus.NewRegistry(),
	}
	go func() { grpcDone <- server_rpc.Serve(grpcCtx, cfg) }()

	agentCtx, cancelAgent := context.WithCancelCause(ctx)
	var conn *agent_rpc.AgentConn
	var workers sync.WaitGroup
	stop := func() error {
		cancelAgent(nil)
		workers.Wait()
		if conn != nil {
			conn.Close()
		}
		stopGRPC(nil)
		return <-grpcDone
	}
	defer func() {
		if err != nil {
			_ = stop()
		}
	}()

	conn, err = agent_rpc.Dial(agentCtx, agent_rpc.DialConfig{
		ServerAddr: listener.Addr().String(), AgentToken: cfg.AgentToken, AgentID: -1,
		KeepaliveTime: time.Minute, KeepaliveTimeout: keepaliveTimeout, AuthRefreshEvery: authRefreshEvery,
	})
	if err != nil {
		return nil, fmt.Errorf("connect benchmark agent: %w", err)
	}
	client := agent_rpc.NewGrpcClient(agentCtx, conn.MainConn)
	const hostname = "benchmark-local"
	agentCtx = metadata.AppendToOutgoingContext(agentCtx, "hostname", hostname)
	id, err := client.RegisterAgent(agentCtx, rpc.AgentInfo{
		Version: version.String(), Backend: backend.Name(), Platform: info.Platform, Capacity: capacity,
	})
	if err != nil {
		return nil, fmt.Errorf("register benchmark agent: %w", err)
	}
	filter := rpc.Filter{Labels: map[string]string{
		"hostname": hostname, "platform": info.Platform, "backend": backend.Name(), "repo": "*",
	}}
	state := &agent.State{Polling: capacity, Metadata: make(map[string]agent.Info)}
	for range capacity {
		workers.Go(func() {
			runner := agent.NewRunner(client, filter, hostname, id, state, backend)
			for agentCtx.Err() == nil {
				if err := runner.Run(agentCtx); err != nil && agentCtx.Err() == nil {
					log.Error().Err(err).Msg("benchmark agent runner failed")
					select {
					case <-agentCtx.Done():
					case <-time.After(500 * time.Millisecond):
					}
				}
			}
		})
	}
	return stop, nil
}
