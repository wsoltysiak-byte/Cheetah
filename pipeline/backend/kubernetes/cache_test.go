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

package kubernetes

import (
	"context"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	kube_core_v1 "k8s.io/api/core/v1"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kube_runtime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kube_testing "k8s.io/client-go/testing"

	buildcache "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/common/cache"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

func runCacheConfig(t *testing.T, env map[string]string) (*config, error) {
	t.Helper()
	for _, prefix := range []string{"CHEETAH", "WOODPECKER"} {
		for _, name := range []string{"_BACKEND_K8S_CACHE_MOUNTS", "_CACHE_UNTRUSTED_MODE", "_CACHE_MAX_SIZE"} {
			t.Setenv(prefix+name, "")
			require.NoError(t, os.Unsetenv(prefix+name))
		}
	}
	for k, v := range env {
		t.Setenv(k, v)
	}

	var conf *config
	cmd := &cli.Command{
		Flags: append(freshFlags(Flags), buildcache.PolicyFlags()...),
		Action: func(ctx context.Context, c *cli.Command) error {
			var err error
			conf, err = configFromCliContext(context.WithValue(ctx, types.CliCommand, c))
			return err
		},
	}
	return conf, cmd.Run(t.Context(), []string{"agent"})
}

func TestConfigFromCliCacheMounts(t *testing.T) {
	root := t.TempDir()
	mount := root + "/{repo_id}:/cache"

	conf, err := runCacheConfig(t, nil)
	require.NoError(t, err)
	assert.Nil(t, conf.Cache, "disabled by default")

	for _, prefix := range []string{"CHEETAH", "WOODPECKER"} {
		conf, err = runCacheConfig(t, map[string]string{prefix + "_BACKEND_K8S_CACHE_MOUNTS": mount})
		require.NoError(t, err, prefix)
		assert.NotNil(t, conf.Cache, prefix)
	}

	_, err = runCacheConfig(t, map[string]string{"CHEETAH_BACKEND_K8S_CACHE_MOUNTS": "relative:/cache"})
	assert.Error(t, err)
	_, err = runCacheConfig(t, map[string]string{
		"CHEETAH_BACKEND_K8S_CACHE_MOUNTS": mount,
		"CHEETAH_CACHE_UNTRUSTED_MODE":     "bogus",
	})
	assert.Error(t, err)
	_, err = runCacheConfig(t, map[string]string{"WOODPECKER_CACHE_MAX_SIZE": "lots"})
	assert.Error(t, err)
}

func cacheEngine(t *testing.T, client *fake.Clientset, mode string) *kube {
	t.Helper()
	manager, err := buildcache.New([]string{t.TempDir() + "/{repo_id}/{trust}:/cache"}, mode, "")
	require.NoError(t, err)
	engine := makeEngine(client)
	engine.config.Cache = manager
	engine.config.StopTimeout = 0
	return engine
}

func cacheStep(uuid string, repoID int64, trusted bool) *types.Step {
	step := makeStep(uuid)
	step.Cache = &types.CacheContext{RepoID: repoID, Trusted: trusted}
	return step
}

func startCachePod(t *testing.T, engine *kube, step *types.Step, task string) *kube_core_v1.Pod {
	t.Helper()
	pod, err := startPod(t.Context(), engine, step, BackendOptions{}, task)
	require.NoError(t, err)
	created, err := engine.client.CoreV1().Pods("test-ns").Get(t.Context(), pod.Name, kube_meta_v1.GetOptions{})
	require.NoError(t, err)
	return created
}

func cacheMount(t *testing.T, pod *kube_core_v1.Pod) (kube_core_v1.Volume, kube_core_v1.VolumeMount) {
	t.Helper()
	var mounts []kube_core_v1.VolumeMount
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.MountPath == "/cache" {
			mounts = append(mounts, m)
		}
	}
	require.Len(t, mounts, 1)
	for _, v := range pod.Spec.Volumes {
		if v.Name == mounts[0].Name {
			return v, mounts[0]
		}
	}
	t.Fatal("cache volume not found")
	return kube_core_v1.Volume{}, kube_core_v1.VolumeMount{}
}

func TestStartPodCacheModes(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		trusted  bool
		mounted  bool
		readOnly bool
	}{
		{name: "trusted writes", mode: "readonly", trusted: true, mounted: true},
		{name: "untrusted readonly", mode: "readonly", mounted: true, readOnly: true},
		{name: "untrusted isolated writes", mode: "isolated", mounted: true},
		{name: "untrusted off", mode: "off"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := cacheEngine(t, fake.NewClientset(), tt.mode)
			pod := startCachePod(t, engine, cacheStep("a-01", 7, tt.trusted), "task-1")
			if !tt.mounted {
				for _, m := range pod.Spec.Containers[0].VolumeMounts {
					assert.NotEqual(t, "/cache", m.MountPath)
				}
				assert.NotContains(t, pod.Spec.NodeSelector, kube_core_v1.LabelOSStable)
				return
			}
			vol, mount := cacheMount(t, pod)
			require.NotNil(t, vol.HostPath)
			require.NotNil(t, vol.HostPath.Type)
			assert.Equal(t, kube_core_v1.HostPathDirectoryOrCreate, *vol.HostPath.Type)
			assert.Equal(t, tt.readOnly, mount.ReadOnly)
			assert.Equal(t, "linux", pod.Spec.NodeSelector[kube_core_v1.LabelOSStable])
			assert.Equal(t, runtime.GOARCH, pod.Spec.NodeSelector[kube_core_v1.LabelArchStable])
		})
	}
}

func TestStartPodCacheUsesConfiguredArchAndIsolatesRepos(t *testing.T) {
	engine := cacheEngine(t, fake.NewClientset(), "readonly")
	engine.config.PodNodeSelector = map[string]string{kube_core_v1.LabelArchStable: "arm64"}

	a := startCachePod(t, engine, cacheStep("a-01", 1, true), "task-a")
	b := startCachePod(t, engine, cacheStep("b-01", 2, true), "task-b")
	assert.Equal(t, "arm64", a.Spec.NodeSelector[kube_core_v1.LabelArchStable])

	volA, _ := cacheMount(t, a)
	volB, _ := cacheMount(t, b)
	assert.NotEqual(t, volA.HostPath.Path, volB.HostPath.Path)
	assert.DirExists(t, volA.HostPath.Path)
}

func TestStartPodWithoutCacheUnchanged(t *testing.T) {
	engine := makeEngine(fake.NewClientset())
	pod := startCachePod(t, engine, cacheStep("a-01", 1, true), "task-1")
	assert.Empty(t, pod.Spec.Volumes)
	assert.Empty(t, pod.Spec.Containers[0].VolumeMounts)
	assert.NotContains(t, pod.Spec.NodeSelector, kube_core_v1.LabelOSStable)
}

func TestDestroyWorkflowHoldsCacheLeaseUntilPodsAreGone(t *testing.T) {
	client := fake.NewClientset()
	engine := cacheEngine(t, client, "readonly")
	step := cacheStep("a-01", 1, true)
	pod := startCachePod(t, engine, step, "task-1")
	require.True(t, engine.config.Cache.HasLease("task-1"))
	conf := &types.Config{Stages: []*types.Stage{{Steps: []*types.Step{step}}}}

	var deleteMode atomic.Int32 // 0: real delete, 1: accepted but pod lingers, 2: API error
	client.PrependReactor("delete", "pods", func(kube_testing.Action) (bool, kube_runtime.Object, error) {
		switch deleteMode.Load() {
		case 1:
			return true, nil, nil
		case 2:
			return true, nil, assert.AnError
		}
		return false, nil, nil
	})

	// The API accepts the delete but the pod keeps terminating.
	deleteMode.Store(1)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	assert.Error(t, engine.DestroyWorkflow(ctx, conf, "task-1"))
	assert.True(t, engine.config.Cache.HasLease("task-1"), "async delete is not proof the pod stopped")

	// Delete API failure also retains the lease.
	deleteMode.Store(2)
	assert.Error(t, engine.DestroyWorkflow(t.Context(), conf, "task-1"))
	assert.True(t, engine.config.Cache.HasLease("task-1"))

	// Once the pod is really NotFound, teardown releases it.
	deleteMode.Store(0)
	require.NoError(t, client.CoreV1().Pods("test-ns").Delete(t.Context(), pod.Name, kube_meta_v1.DeleteOptions{}))
	require.NoError(t, engine.DestroyWorkflow(t.Context(), conf, "task-1"))
	assert.False(t, engine.config.Cache.HasLease("task-1"))
}
