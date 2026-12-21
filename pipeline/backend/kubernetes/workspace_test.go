// Copyright 2026 Woodpecker Authors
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
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	kube_core_v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	kube_meta_v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func quantity(s string) *resource.Quantity {
	q := resource.MustParse(s)
	return &q
}

func TestNewWorkspaceEmptyDir(t *testing.T) {
	tests := []struct {
		name   string
		memory bool
		size   string
		want   *kube_core_v1.EmptyDirVolumeSource
	}{
		{name: "disk", want: &kube_core_v1.EmptyDirVolumeSource{}},
		{name: "memory", memory: true, want: &kube_core_v1.EmptyDirVolumeSource{Medium: kube_core_v1.StorageMediumMemory}},
		{name: "size limit", size: "2Gi", want: &kube_core_v1.EmptyDirVolumeSource{SizeLimit: quantity("2Gi")}},
		{
			name:   "memory with size limit",
			memory: true,
			size:   "512Mi",
			want:   &kube_core_v1.EmptyDirVolumeSource{Medium: kube_core_v1.StorageMediumMemory, SizeLimit: quantity("512Mi")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newWorkspaceEmptyDir(tt.memory, tt.size)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewWorkspaceEmptyDirInvalidSize(t *testing.T) {
	_, err := newWorkspaceEmptyDir(false, "2GiB")
	assert.ErrorContains(t, err, `invalid backend-k8s-workspace-emptydir-size-limit "2GiB": quantities must match the regular expression`)

	_, err = newWorkspaceEmptyDir(true, "-1Gi")
	assert.EqualError(t, err, `invalid backend-k8s-workspace-emptydir-size-limit "-1Gi": must not be negative`)
}

// Copy only exported flag fields so parsed state cannot leak between test runs.
func freshFlags(t *testing.T, flags []cli.Flag) []cli.Flag {
	t.Helper()
	fresh := make([]cli.Flag, len(flags))
	for i, flag := range flags {
		src := reflect.ValueOf(flag).Elem()
		dst := reflect.New(src.Type())
		for j := range src.NumField() {
			if src.Type().Field(j).IsExported() {
				dst.Elem().Field(j).Set(src.Field(j))
			}
		}
		cloned, ok := reflect.TypeAssert[cli.Flag](dst)
		require.True(t, ok, "cloned flag of type %T must implement cli.Flag", flag)
		fresh[i] = cloned
	}
	return fresh
}

func runK8sConfig(t *testing.T, env map[string]string) (*config, error) {
	t.Helper()
	for _, prefix := range []string{"CHEETAH", "WOODPECKER"} {
		for _, suffix := range []string{"", "_MEMORY", "_SIZE_LIMIT"} {
			name := prefix + "_BACKEND_K8S_WORKSPACE_EMPTYDIR" + suffix
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	for k, v := range env {
		t.Setenv(k, v)
	}

	var conf *config
	cmd := &cli.Command{
		Flags: freshFlags(t, Flags),
		Action: func(ctx context.Context, c *cli.Command) error {
			var err error
			conf, err = configFromCliContext(context.WithValue(ctx, types.CliCommand, c))
			return err
		},
	}
	return conf, cmd.Run(t.Context(), []string{"agent"})
}

func TestConfigFromCliWorkspaceEmptyDir(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want *kube_core_v1.EmptyDirVolumeSource
	}{
		{name: "default"},
		{
			name: "options without enable",
			env:  map[string]string{"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR_MEMORY": "true", "CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR_SIZE_LIMIT": "invalid"},
		},
		{
			name: "cheetah env",
			env: map[string]string{
				"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR":            "true",
				"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR_MEMORY":     "true",
				"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR_SIZE_LIMIT": "2Gi",
			},
			want: &kube_core_v1.EmptyDirVolumeSource{Medium: kube_core_v1.StorageMediumMemory, SizeLimit: quantity("2Gi")},
		},
		{
			name: "woodpecker env",
			env:  map[string]string{"WOODPECKER_BACKEND_K8S_WORKSPACE_EMPTYDIR": "true"},
			want: &kube_core_v1.EmptyDirVolumeSource{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conf, err := runK8sConfig(t, tt.env)
			require.NoError(t, err)
			assert.Equal(t, tt.want, conf.WorkspaceEmptyDir)
		})
	}
}

func TestConfigFromCliWorkspaceEmptyDirInvalidSize(t *testing.T) {
	_, err := runK8sConfig(t, map[string]string{
		"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR":            "true",
		"CHEETAH_BACKEND_K8S_WORKSPACE_EMPTYDIR_SIZE_LIMIT": "lots",
	})
	assert.ErrorContains(t, err, `invalid backend-k8s-workspace-emptydir-size-limit "lots"`)
}

func TestPodWorkspaceVolumeSource(t *testing.T) {
	step := &types.Step{
		Name:          "build",
		Image:         "alpine",
		UUID:          "01he8bebctabr3kgk0qj36d2me-0",
		WorkingDir:    "/cheetah/src",
		WorkspaceBase: "/cheetah",
		Environment:   make(map[string]string),
		Volumes:       []string{"wp_01he8_default:/cheetah", "cache:/cache"},
	}
	cache := kube_core_v1.Volume{
		Name:                  "cache",
		PersistentVolumeClaim: &kube_core_v1.PersistentVolumeClaimVolumeSource{ClaimName: "cache"},
	}

	tests := []struct {
		name      string
		emptyDir  *kube_core_v1.EmptyDirVolumeSource
		workspace kube_core_v1.VolumeSource
	}{
		{
			name:      "default PVC",
			workspace: kube_core_v1.VolumeSource{PersistentVolumeClaim: &kube_core_v1.PersistentVolumeClaimVolumeSource{ClaimName: "wp-01he8-default"}},
		},
		{
			name:      "emptyDir disk",
			emptyDir:  &kube_core_v1.EmptyDirVolumeSource{},
			workspace: kube_core_v1.VolumeSource{EmptyDir: &kube_core_v1.EmptyDirVolumeSource{}},
		},
		{
			name:     "emptyDir memory with size limit",
			emptyDir: &kube_core_v1.EmptyDirVolumeSource{Medium: kube_core_v1.StorageMediumMemory, SizeLimit: quantity("1Gi")},
			workspace: kube_core_v1.VolumeSource{EmptyDir: &kube_core_v1.EmptyDirVolumeSource{
				Medium:    kube_core_v1.StorageMediumMemory,
				SizeLimit: quantity("1Gi"),
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod, err := mkPod(step, &config{Namespace: "cheetah", WorkspaceEmptyDir: tt.emptyDir}, "wp-01he8", "linux/amd64", BackendOptions{}, taskUUID)
			require.NoError(t, err)
			assert.Equal(t, []kube_core_v1.Volume{
				{Name: "wp-01he8-default", VolumeSource: tt.workspace},
				cache,
			}, pod.Spec.Volumes)
			assert.Equal(t, []kube_core_v1.VolumeMount{
				{Name: "wp-01he8-default", MountPath: "/cheetah"},
				{Name: "cache", MountPath: "/cache"},
			}, pod.Spec.Containers[0].VolumeMounts)
		})
	}
}

func TestGetConfigCopiesWorkspaceEmptyDir(t *testing.T) {
	engine := kube{config: &config{WorkspaceEmptyDir: &kube_core_v1.EmptyDirVolumeSource{SizeLimit: quantity("1Gi")}}}
	conf := engine.getConfig()
	conf.WorkspaceEmptyDir.Medium = kube_core_v1.StorageMediumMemory
	conf.WorkspaceEmptyDir.SizeLimit.Set(1)

	assert.Equal(t, &kube_core_v1.EmptyDirVolumeSource{SizeLimit: quantity("1Gi")}, engine.config.WorkspaceEmptyDir)
}

func workspaceWorkflow() *types.Config {
	return &types.Config{
		Volume: "wp_01he8_default:/cheetah",
		Stages: []*types.Stage{{Steps: []*types.Step{{UUID: "build-01", Name: "build", OrgID: 1}}}},
	}
}

func pvcActions(client *fake.Clientset) []string {
	var verbs []string
	for _, action := range client.Actions() {
		if action.GetResource().Resource == "persistentvolumeclaims" {
			verbs = append(verbs, action.GetVerb())
		}
	}
	return verbs
}

func TestWorkflowWorkspaceLifecycle(t *testing.T) {
	tests := []struct {
		name     string
		emptyDir *kube_core_v1.EmptyDirVolumeSource
		actions  []string
	}{
		{name: "default PVC", actions: []string{"create", "delete"}},
		{name: "emptyDir", emptyDir: &kube_core_v1.EmptyDirVolumeSource{Medium: kube_core_v1.StorageMediumMemory}, actions: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientset()
			engine := kube{
				client: client,
				config: &config{Namespace: "test-ns", VolumeSize: "1Gi", WorkspaceEmptyDir: tt.emptyDir},
			}
			conf := workspaceWorkflow()

			require.NoError(t, engine.SetupWorkflow(t.Context(), conf, "task-1"))
			_, err := client.CoreV1().Services("test-ns").Get(t.Context(), "wp-hsvc-task-1", kube_meta_v1.GetOptions{})
			require.NoError(t, err, "headless service should be created")

			require.NoError(t, engine.DestroyWorkflow(t.Context(), conf, "task-1"))
			assert.Equal(t, tt.actions, pvcActions(client))

			pvcs, err := client.CoreV1().PersistentVolumeClaims("test-ns").List(t.Context(), kube_meta_v1.ListOptions{})
			require.NoError(t, err)
			assert.Empty(t, pvcs.Items)
			_, err = client.CoreV1().Services("test-ns").Get(t.Context(), "wp-hsvc-task-1", kube_meta_v1.GetOptions{})
			assert.Error(t, err, "headless service should be deleted")
		})
	}
}
