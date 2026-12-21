// Copyright 2022 Woodpecker Authors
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

package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/containerd/errdefs"
	"github.com/docker/go-connections/tlsconfig"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/jsonmessage"
	"github.com/moby/term"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker/pool"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/httputil"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/timing"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/utils"
	"golang.org/x/sync/errgroup"
)

const (
	containerKillTimeout               = 5 // seconds
	volumeRetryWait      time.Duration = 1 * time.Second
	maxRetry             uint          = 3
)

type docker struct {
	client client.APIClient
	info   system.Info
	config config

	warmPool        *pool.Pool
	warmWorkflowsMu sync.RWMutex
	warmWorkflows   map[string]*warmWorkflow

	// stepStates tracks steps that were started and whose WaitStep has not
	// returned yet. DestroyStep stores the exit state of such a step before it
	// removes the container, so a WaitStep that only runs after the removal
	// can still report how the step ended.
	stepStatesMu sync.Mutex
	stepStates   map[string]*backend_types.State
}

const (
	EngineName           = "docker"
	networkDriverNAT     = "nat"
	networkDriverBridge  = "bridge"
	volumeDriver         = "local"
	workspaceHolderImage = "registry.k8s.io/pause:3.10"
)

// New returns a new Docker Backend.
func New() backend_types.Backend {
	return &docker{
		client: nil,
	}
}

func (e *docker) Name() string {
	return EngineName
}

func (e *docker) IsAvailable(ctx context.Context) bool {
	c, _ := ctx.Value(backend_types.CliCommand).(*cli.Command)
	if c != nil && c.IsSet("backend-docker-host") {
		return true
	}
	if runtime.GOOS == "darwin" {
		return resolveDockerHost(runtime.GOOS, c, defaultDarwinDockerHost) != ""
	}
	_, err := os.Stat(defaultDockerSocket)
	return err == nil
}

func httpClientOfOpts(dockerCertPath string, verifyTLS bool) (*http.Client, error) {
	if dockerCertPath == "" {
		return nil, nil
	}

	options := tlsconfig.Options{
		CAFile:             filepath.Join(dockerCertPath, "ca.pem"),
		CertFile:           filepath.Join(dockerCertPath, "cert.pem"),
		KeyFile:            filepath.Join(dockerCertPath, "key.pem"),
		InsecureSkipVerify: !verifyTLS,
	}
	tlsConf, err := tlsconfig.Client(options)
	if err != nil {
		return nil, fmt.Errorf("could not create TLS config from docker backend certificates: %w", err)
	}

	// client.WithHost can only configure a plain *http.Transport, so it must not be wrapped.
	return &http.Client{
		Transport:     &http.Transport{TLSClientConfig: tlsConf},
		CheckRedirect: client.CheckRedirect,
	}, nil
}

func (e *docker) Flags() []cli.Flag {
	return Flags
}

// Load new client for Docker Backend using environment variables.
func (e *docker) Load(ctx context.Context) (*backend_types.BackendInfo, error) {
	c, ok := ctx.Value(backend_types.CliCommand).(*cli.Command)
	if !ok {
		return nil, backend_types.ErrNoCliContextFound
	}

	dockerClientOpts := []client.Opt{client.WithUserAgent(httputil.UserAgent("backend-docker"))}
	httpClient, err := httpClientOfOpts(c.String("backend-docker-cert"), c.Bool("backend-docker-tls-verify"))
	if err != nil {
		return nil, err
	}
	if httpClient != nil {
		dockerClientOpts = append(dockerClientOpts, client.WithHTTPClient(httpClient))
	}
	if dockerHost := resolveDockerHost(runtime.GOOS, c, defaultDarwinDockerHost); dockerHost != "" {
		dockerClientOpts = append(dockerClientOpts, client.WithHost(dockerHost))
	}
	if dockerAPIVersion := c.String("backend-docker-api-version"); dockerAPIVersion != "" {
		dockerClientOpts = append(dockerClientOpts, client.WithAPIVersion(dockerAPIVersion))
	}

	cl, err := client.New(dockerClientOpts...)
	if err != nil {
		return nil, err
	}
	e.client = cl

	info, err := cl.Info(ctx, client.InfoOptions{})
	if err != nil {
		return nil, err
	}

	e.info = info.Info

	e.config, err = configFromCli(c)
	if err != nil {
		return nil, err
	}
	if e.config.cache != nil && e.info.OSType != "linux" {
		return nil, fmt.Errorf("build cache mounts require a Linux Docker daemon (got %q)", e.info.OSType)
	}

	e.warmPool = nil
	// The containers run on the daemon's OS, which can differ from the agent's OS.
	if e.config.warmPool != nil && e.info.OSType == "linux" {
		host, err := toHostConfig(&backend_types.Step{}, &e.config)
		if err != nil {
			return nil, err
		}
		// The pool outlives backend loading and is stopped by Close.
		e.warmPool = pool.New(context.WithoutCancel(ctx), dockerWarmRuntime{client: e.client, host: *host}, *e.config.warmPool)
	}
	return &backend_types.BackendInfo{
		Platform: e.info.OSType + "/" + normalizeArchType(e.info.Architecture),
	}, nil
}

func (e *docker) SetupWorkflow(ctx context.Context, conf *backend_types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msg("create workflow environment")

	if conf.SharedWorkspace == "" {
		if err := e.createWorkspaceVolume(ctx, conf.Volume); err != nil {
			return err
		}
	} else if e.info.OSType != "linux" {
		return fmt.Errorf("split workflow workspaces require a Linux Docker daemon (got %q)", e.info.OSType)
	}

	networkDriver := networkDriverBridge
	if e.info.OSType == "windows" {
		networkDriver = networkDriverNAT
	}
	result, err := e.client.NetworkCreate(ctx, conf.Network, client.NetworkCreateOptions{
		Driver:     networkDriver,
		EnableIPv6: &e.config.enableIPv6,
	})
	if err == nil && conf.SharedWorkspace == "" && e.warmPool != nil && result.ID != "" {
		e.warmWorkflowsMu.Lock()
		if e.warmWorkflows == nil {
			e.warmWorkflows = make(map[string]*warmWorkflow)
		}
		e.warmWorkflows[taskUUID] = &warmWorkflow{network: conf.Network, networkID: result.ID, volume: conf.Volume}
		e.warmWorkflowsMu.Unlock()
	}
	return err
}

func (e *docker) createWorkspaceVolume(ctx context.Context, volume string) error {
	volumeOpts := client.VolumeCreateOptions{
		Name:   volume,
		Driver: volumeDriver,
	}
	if e.config.workspaceTmpfs {
		if e.info.OSType != "linux" {
			return fmt.Errorf("tmpfs workspaces require a Linux Docker daemon (got %q)", e.info.OSType)
		}
		volumeOpts.DriverOpts = map[string]string{"type": "tmpfs", "device": "tmpfs"}
		if size := e.config.workspaceTmpfsSize; size != "" {
			if !validTmpfsSize(size) {
				return fmt.Errorf("invalid backend-docker-workspace-tmpfs-size %q: expected a positive integer in bytes or with a k, m, or g suffix (e.g. 512m)", size)
			}
			volumeOpts.DriverOpts["o"] = "size=" + size
		}
	}

	if _, err := e.client.VolumeCreate(ctx, volumeOpts); err != nil {
		if e.config.workspaceTmpfs {
			return fmt.Errorf("could not create tmpfs workspace volume %q: %w", volume, err)
		}
		return err
	}
	if e.config.workspaceTmpfs {
		if err := e.startWorkspaceHolder(ctx, volume); err != nil {
			return fmt.Errorf("could not mount tmpfs workspace volume %q: %w", volume, err)
		}
	}
	return nil
}

// removeWorkspaceVolume reports whether the optional tmpfs holder was removed.
func (e *docker) removeWorkspaceVolume(ctx context.Context, volume string, hasCacheLease bool) bool {
	holderRemoved := true
	if e.config.workspaceTmpfs {
		name := workspaceHolderName(volume)
		if _, err := e.client.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true}); !isContainerRemoved(err, hasCacheLease) {
			holderRemoved = false
			log.Error().Err(err).Str("container", name).Msg("could not remove tmpfs workspace holder")
		}
	}

	_, err := backoff.Retry(ctx, func() (any, error) {
		_, err := e.client.VolumeRemove(ctx, volume, client.VolumeRemoveOptions{Force: true})
		if err != nil && isErrVolumeInUse(err) {
			return nil, err
		}
		return nil, nil
	}, backoff.WithMaxTries(maxRetry), backoff.WithBackOff(&backoff.ExponentialBackOff{
		InitialInterval: volumeRetryWait,
		Multiplier:      2, //nolint:mnd
	}))
	if err != nil {
		log.Error().Err(err).Msgf("could not remove volume '%s'", volume)
	}
	return holderRemoved
}

func workspaceHolderName(volume string) string {
	return volume + "_tmpfs"
}

// Docker unmounts a local tmpfs volume when its last container stops. Hold the
// mount for the whole workflow so files survive gaps between step containers.
func (e *docker) startWorkspaceHolder(ctx context.Context, volume string) error {
	opts := client.ContainerCreateOptions{
		Name:   workspaceHolderName(volume),
		Config: &container.Config{Image: workspaceHolderImage},
		HostConfig: &container.HostConfig{
			NetworkMode: "none",
			Mounts: []mount.Mount{{
				Type:          mount.TypeVolume,
				Source:        volume,
				Target:        "/workspace",
				ReadOnly:      true,
				VolumeOptions: &mount.VolumeOptions{NoCopy: true},
			}},
		},
	}
	_, err := e.client.ContainerCreate(ctx, opts)
	if errdefs.IsNotFound(err) {
		pull, pullErr := e.client.ImagePull(ctx, workspaceHolderImage, client.ImagePullOptions{})
		if pullErr != nil {
			return fmt.Errorf("could not pull workspace holder image: %w", pullErr)
		}
		if pullErr := pull.Wait(ctx); pullErr != nil {
			return fmt.Errorf("could not pull workspace holder image: %w", pullErr)
		}
		_, err = e.client.ContainerCreate(ctx, opts)
	}
	if err != nil {
		return fmt.Errorf("could not create workspace holder: %w", err)
	}

	if _, err := e.client.ContainerStart(ctx, opts.Name, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("could not start workspace holder (check tmpfs size and available memory): %w", err)
	}
	return nil
}

func (e *docker) StartStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	options, err := parseBackendOptions(step)
	if err != nil {
		log.Error().Err(err).Msg("could not parse backend options")
	}

	log.Trace().Str("taskUUID", taskUUID).Msgf("start step %s", step.Name)

	config, err := e.toConfig(step, options)
	if err != nil {
		return err
	}
	if e.warmPool != nil {
		started, err := e.startWarmStep(ctx, step, taskUUID, config)
		if started || err != nil {
			return err
		}
	}
	hostConfig, err := toHostConfig(step, &e.config)
	if err != nil {
		return err
	}
	containerName := toContainerName(step)

	// create pull options with encoded authorization credentials.
	pullOpts := client.ImagePullOptions{}
	if step.AuthConfig.Username != "" && step.AuthConfig.Password != "" {
		pullOpts.RegistryAuth, _ = encodeAuthToBase64(step.AuthConfig)
	}

	pipelineID := timing.PipelineID(ctx)
	imageDetails := []string{"workflow_id", taskUUID, "step_id", step.UUID, "step", step.Name, "step_type", string(step.Type), "image", config.Image}
	timing.Record(pipelineID, "image_prepare_start", imageDetails...)
	pulled := false

	// automatically pull the latest version of the image if requested
	// by the process configuration.
	if step.Pull {
		pulled = true
		timing.Record(pipelineID, "image_pull_start", imageDetails...)
		responseBody, pErr := e.client.ImagePull(ctx, config.Image, pullOpts)
		if pErr == nil {
			// TODO(1936): show image pull progress in web-ui
			fd, isTerminal := term.GetFdInfo(os.Stdout)
			if err := jsonmessage.DisplayJSONMessagesStream(responseBody, os.Stdout, fd, isTerminal, nil); err != nil {
				log.Error().Err(err).Msg("DisplayJSONMessagesStream")
			}
			responseBody.Close()
		}
		timing.Record(pipelineID, "image_pull_return", append(imageDetails, "outcome", timing.Outcome(pErr))...)
		// Fix "Show warning when fail to auth to docker registry"
		// (https://web.archive.org/web/20201023145804/https://github.com/drone/drone/issues/1917)
		if pErr != nil && step.AuthConfig.Password != "" {
			return pErr
		}
	}

	// Add default volumes without appending into the step's volume backing array.
	hostConfig.Binds = utils.DeduplicateStrings(append(slices.Clip(hostConfig.Binds), e.config.volumes...))

	if e.config.cache != nil {
		mounts, err := e.config.cache.Acquire(taskUUID, step, normalizeArchType(e.info.Architecture))
		if err != nil {
			return fmt.Errorf("acquire build cache for step %q: %w", step.Name, err)
		}
		if len(mounts) != 0 {
			hostConfig.Mounts = make([]mount.Mount, len(mounts))
			for i, m := range mounts {
				hostConfig.Mounts[i] = mount.Mount{
					Type:     mount.TypeBind,
					Source:   m.Source,
					Target:   m.Target,
					ReadOnly: m.ReadOnly,
				}
			}
		}
	}

	_, err = e.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     config,
		HostConfig: hostConfig,
		Name:       containerName,
	})
	if errdefs.IsNotFound(err) {
		// automatically pull and try to re-create the image if the
		// failure is caused because the image does not exist.
		timing.Record(pipelineID, "image_cache", append(imageDetails, "cache", "miss")...)
		timing.Record(pipelineID, "image_pull_start", imageDetails...)
		responseBody, pErr := e.client.ImagePull(ctx, config.Image, pullOpts)
		if pErr != nil {
			timing.Record(pipelineID, "image_pull_return", append(imageDetails, "outcome", "error")...)
			return pErr
		}
		// TODO(1936): show image pull progress in web-ui
		fd, isTerminal := term.GetFdInfo(os.Stdout)
		if err := jsonmessage.DisplayJSONMessagesStream(responseBody, os.Stdout, fd, isTerminal, nil); err != nil {
			log.Error().Err(err).Msg("DisplayJSONMessagesStream")
		}
		responseBody.Close()
		timing.Record(pipelineID, "image_pull_return", append(imageDetails, "outcome", "ok")...)

		_, err = e.client.ContainerCreate(ctx, client.ContainerCreateOptions{
			Config:     config,
			HostConfig: hostConfig,
			Name:       containerName,
		})
	} else if err == nil && !pulled {
		// Creation succeeded without any pull, so the image was already local.
		timing.Record(pipelineID, "image_cache", append(imageDetails, "cache", "hit")...)
	}
	timing.Record(pipelineID, "image_prepare_return", append(imageDetails, "outcome", timing.Outcome(err))...)
	if err != nil {
		return err
	}

	if len(step.NetworkMode) == 0 {
		for _, net := range step.Networks {
			_, err = e.client.NetworkConnect(ctx, net.Name, client.NetworkConnectOptions{
				EndpointConfig: &network.EndpointSettings{
					Aliases: net.Aliases,
				},
				Container: containerName,
			})
			if err != nil {
				return err
			}
		}

		// join the container to an existing network
		if e.config.network != "" {
			_, err = e.client.NetworkConnect(ctx, e.config.network, client.NetworkConnectOptions{
				Container: containerName,
			})
			if err != nil {
				return err
			}
		}
	}

	if _, err = e.client.ContainerStart(ctx, containerName, client.ContainerStartOptions{}); err != nil {
		return err
	}
	e.trackStep(containerName)
	return nil
}

// trackStep marks a started container as waiting for its WaitStep to finish.
func (e *docker) trackStep(containerName string) {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	if e.stepStates == nil {
		e.stepStates = make(map[string]*backend_types.State)
	}
	e.stepStates[containerName] = nil
}

// untrackStep forgets a container and returns the state DestroyStep recorded for it, if any.
func (e *docker) untrackStep(containerName string) *backend_types.State {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	st := e.stepStates[containerName]
	delete(e.stepStates, containerName)
	return st
}

// recordStepState stores the state of a tracked container. Containers that are
// not tracked (WaitStep already returned) are ignored, so nothing piles up.
func (e *docker) recordStepState(containerName string, st *backend_types.State) {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	if _, ok := e.stepStates[containerName]; ok {
		e.stepStates[containerName] = st
	}
}

func (e *docker) isStepTracked(containerName string) bool {
	e.stepStatesMu.Lock()
	defer e.stepStatesMu.Unlock()
	_, ok := e.stepStates[containerName]
	return ok
}

func stateFromInspect(info client.ContainerInspectResult) *backend_types.State {
	exitCode := info.Container.State.ExitCode
	// Windows Docker may return 4294967295 for abnormal exits.
	if int64(exitCode) == int64(math.MaxUint32) {
		exitCode = -1
	}

	return &backend_types.State{
		Exited:    true,
		ExitCode:  exitCode,
		OOMKilled: info.Container.State.OOMKilled,
	}
}

func (e *docker) WaitStep(ctx context.Context, step *backend_types.Step, taskUUID string) (*backend_types.State, error) {
	log := log.Logger.With().Str("taskUUID", taskUUID).Str("stepUUID", step.UUID).Logger()
	log.Trace().Msgf("wait for step %s", step.Name)
	if run := e.warmStep(taskUUID, step.UUID); run != nil {
		return run.wait(ctx)
	}
	containerName := toContainerName(step)

	// If the container is removed by DestroyStep before we get to wait for it
	// (a detached step whose log stream closed late), fall back to the state
	// DestroyStep recorded instead of failing with "no such container".
	defer e.untrackStep(containerName)
	removed := func(err error) (*backend_types.State, error) {
		if errdefs.IsNotFound(err) {
			if st := e.untrackStep(containerName); st != nil {
				log.Debug().Msgf("container of step %s was removed before wait, using recorded state", step.Name)
				return st, nil
			}
		}
		return nil, err
	}

	wait := e.client.ContainerWait(ctx, containerName, client.ContainerWaitOptions{})
	select {
	case resp := <-wait.Result:
		log.Trace().Msgf("ContainerWait returned with resp: %v", resp)
		if resp.Error != nil {
			return nil, fmt.Errorf("ContainerWait error: %s", resp.Error.Message)
		}
	case err := <-wait.Error:
		log.Trace().Msgf("ContainerWait returned with err: %v", err)
		return removed(err)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	info, err := e.client.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{})
	if err != nil {
		return removed(err)
	}

	return stateFromInspect(info), nil
}

func (e *docker) TailStep(ctx context.Context, step *backend_types.Step, taskUUID string) (io.ReadCloser, error) {
	log.Trace().Str("taskUUID", taskUUID).Msgf("tail logs of step %s", step.Name)
	if run := e.warmStep(taskUUID, step.UUID); run != nil {
		return run.exec.tail(), nil
	}
	logs, err := e.client.ContainerLogs(ctx, toContainerName(step), client.ContainerLogsOptions{
		Follow:     true,
		ShowStdout: true,
		ShowStderr: true,
		Details:    false,
		Timestamps: false,
	})
	if err != nil {
		return nil, err
	}
	rc, wc := io.Pipe()

	// de multiplex 'logs' who contains two streams, previously multiplexed together using StdWriter
	go func() {
		_, _ = stdcopy.StdCopy(wc, wc, logs)
		_ = logs.Close()
		_ = wc.Close()
	}()
	return rc, nil
}

func (e *docker) DestroyStep(ctx context.Context, step *backend_types.Step, taskUUID string) error {
	return e.destroyStep(ctx, step, taskUUID, false)
}

func (e *docker) destroyStep(ctx context.Context, step *backend_types.Step, taskUUID string, confirmRemoval bool) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("stop step %s", step.Name)
	if run := e.warmStep(taskUUID, step.UUID); run != nil {
		return run.destroy()
	}
	containerName := toContainerName(step)
	var stopErr error

	// we first signal to the container to stop ...
	if _, err := e.client.ContainerStop(ctx, containerName, client.ContainerStopOptions{
		Timeout: new(int(e.config.stopTimeout)),
	}); err != nil && !isErrContainerNotFoundOrNotRunning(err) {
		// we do not return error yet as we try to kill it first
		stopErr = fmt.Errorf("could not stop container '%s': %w", step.Name, err)
	}

	// ... and if stop does not work just force kill it
	if _, err := e.client.ContainerKill(ctx, containerName, client.ContainerKillOptions{
		Signal: "9",
	}); err != nil && !isErrContainerNotFoundOrNotRunning(err) {
		return errors.Join(stopErr, fmt.Errorf("could not kill container '%s': %w", step.Name, err))
	}

	// A step that is still being waited on (a detached step stopped by the
	// workflow teardown) may call WaitStep only after the container is gone.
	// Keep its final state so WaitStep can still report it.
	if e.isStepTracked(containerName) {
		if info, err := e.client.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{}); err == nil {
			e.recordStepState(containerName, stateFromInspect(info))
		}
	}

	// now we clean up files left
	if _, err := e.client.ContainerRemove(ctx, containerName, removeOpts); !isContainerRemoved(err, confirmRemoval) {
		return fmt.Errorf("could not remove container '%s': %w", step.Name, err)
	}

	return nil
}

func (e *docker) DestroyWorkflow(ctx context.Context, conf *backend_types.Config, taskUUID string) error {
	log.Trace().Str("taskUUID", taskUUID).Msgf("delete workflow environment")
	if workflow := e.warmWorkflow(taskUUID); workflow != nil {
		workflow.mu.Lock()
		workflow.closing = true
		workflow.mu.Unlock()
		defer func() {
			e.warmWorkflowsMu.Lock()
			delete(e.warmWorkflows, taskUUID)
			e.warmWorkflowsMu.Unlock()
		}()
	}
	hasCacheLease := e.config.cache.HasLease(taskUUID)
	errWG := errgroup.Group{}

	for _, stage := range conf.Stages {
		for _, step := range stage.Steps {
			errWG.Go(func() error {
				return e.destroyStep(ctx, step, taskUUID, hasCacheLease)
			})
		}
	}

	containersRemoved := true
	if err := errWG.Wait(); err != nil {
		containersRemoved = false
		log.Error().Err(err).Str("taskUUID", taskUUID).Msg("could not destroy all containers")
	}

	if e.warmPool != nil {
		if err := e.warmPool.EvictScope(ctx, taskUUID); err != nil {
			log.Error().Err(err).Str("taskUUID", taskUUID).Msg("could not remove warm workflow containers")
		}
	}
	if conf.SharedWorkspace == "" && !e.removeWorkspaceVolume(ctx, conf.Volume, hasCacheLease) {
		containersRemoved = false
	}

	if _, err := e.client.NetworkRemove(ctx, conf.Network, client.NetworkRemoveOptions{}); err != nil {
		log.Error().Err(err).Msgf("could not remove network '%s'", conf.Network)
	}

	if hasCacheLease && containersRemoved {
		if err := e.config.cache.Release(taskUUID); err != nil {
			return fmt.Errorf("release build cache for workflow %q: %w", taskUUID, err)
		}
	}

	return nil
}

var removeOpts = client.ContainerRemoveOptions{
	RemoveVolumes: true,
	RemoveLinks:   false,
	Force:         false,
}

// normalizeArchType converts the arch type reported by docker info into
// the runtime.GOARCH format
// TODO: find out if we we need to convert other arch types too
func normalizeArchType(s string) string {
	switch s {
	case "x86_64":
		return "amd64"
	case "aarch64":
		return "arm64"
	default:
		return s
	}
}
