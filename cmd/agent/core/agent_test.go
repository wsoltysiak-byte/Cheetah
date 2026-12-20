// Copyright 2023 Woodpecker Authors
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

package core

import (
	"context"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	agent_rpc "github.com/wsoltysiak-byte/cheetah/v3/agent/rpc"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/docker"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/kubernetes"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/local"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

func TestStringSliceAddToMap(t *testing.T) {
	tests := []struct {
		name     string
		sl       []string
		m        map[string]string
		expected map[string]string
		err      bool
	}{
		{
			name: "add values to map",
			sl:   []string{"foo=bar", "baz=qux=nux"},
			m:    make(map[string]string),
			expected: map[string]string{
				"foo": "bar",
				"baz": "qux=nux",
			},
			err: false,
		},
		{
			name:     "empty slice",
			sl:       []string{},
			m:        make(map[string]string),
			expected: make(map[string]string),
			err:      false,
		},
		{
			name:     "missing value",
			sl:       []string{"foo", "baz=qux"},
			m:        make(map[string]string),
			expected: make(map[string]string),
			err:      true,
		},
		{
			name:     "empty string in slice",
			sl:       []string{"foo=bar", "", "baz=qux"},
			m:        make(map[string]string),
			expected: map[string]string{"foo": "bar", "baz": "qux"},
			err:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := stringSliceAddToMap(tt.sl, tt.m)

			if tt.err {
				assert.Error(t, err)
			} else {
				assert.EqualValues(t, tt.expected, tt.m)
			}
		})
	}
}

func TestGrpcDialConfigUsesRegisteredKeepaliveFlags(t *testing.T) {
	t.Setenv("CHEETAH_KEEPALIVE_TIME", "10m")
	t.Setenv("CHEETAH_KEEPALIVE_TIMEOUT", "30s")

	app := GenApp(nil)
	var dialConfig agent_rpc.DialConfig
	app.Action = func(_ context.Context, c *cli.Command) error {
		dialConfig = grpcDialConfig(c, AgentConfig{}, false)
		return nil
	}
	assert.NoError(t, app.Run(t.Context(), []string{"cheetah-agent"}))

	assert.Equal(t, 10*time.Minute, dialConfig.KeepaliveTime)
	assert.Equal(t, 30*time.Second, dialConfig.KeepaliveTimeout)
}

func TestCacheFlagsWithDockerAndKubernetes(t *testing.T) {
	app := GenApp([]types.Backend{docker.New(), kubernetes.New()})
	// Keep CLI parsing state local instead of mutating package-level flags.
	for i, flag := range app.Flags {
		src := reflect.ValueOf(flag).Elem()
		dst := reflect.New(src.Type())
		for j := range src.NumField() {
			if src.Type().Field(j).IsExported() {
				dst.Elem().Field(j).Set(src.Field(j))
			}
		}
		app.Flags[i] = dst.Interface().(cli.Flag)
	}

	const dockerMount = "/var/cache/cheetah/docker/{repo_id}:/build-cache"
	const k8sMount = "/var/cache/cheetah/k8s/{repo_id}:/build-cache"
	app.Action = func(_ context.Context, c *cli.Command) error {
		assert.Equal(t, "isolated", c.String("cache-untrusted-mode"))
		assert.Equal(t, "2g", c.String("cache-max-size"))
		assert.Equal(t, []string{dockerMount}, c.StringSlice("backend-docker-cache-mounts"))
		assert.Equal(t, []string{k8sMount}, c.StringSlice("backend-k8s-cache-mounts"))
		return nil
	}
	require.NoError(t, app.Run(t.Context(), []string{
		"cheetah-agent",
		"--backend-docker-cache-mounts", dockerMount,
		"--backend-k8s-cache-mounts", k8sMount,
		"--cache-untrusted-mode", "isolated",
		"--cache-max-size", "2g",
	}))
}

func TestAgentSecretNotInEnvironment(t *testing.T) {
	if _, err := exec.LookPath("env"); err != nil {
		t.Skip("env binary not found")
	}
	t.Setenv("CHEETAH_AGENT_SECRET", "agent-secret-value")

	app := GenApp(nil)
	var token string
	app.Action = func(_ context.Context, c *cli.Command) error {
		token = c.String("grpc-token")
		return nil
	}
	require.NoError(t, app.Run(t.Context(), []string{"cheetah-agent"}))

	assert.Equal(t, "agent-secret-value", token)
	_, found := envx.Lookup("CHEETAH_AGENT_SECRET")
	assert.False(t, found, "CHEETAH_AGENT_SECRET still in agent environment")

	// a local backend step must not inherit the secret from the agent
	backend := local.New()
	step := &types.Step{UUID: "env", Name: "env", Type: types.StepTypePlugin, Image: "env"}
	require.NoError(t, backend.SetupWorkflow(t.Context(), &types.Config{}, "task"))
	defer func() { assert.NoError(t, backend.DestroyWorkflow(t.Context(), &types.Config{}, "task")) }()
	require.NoError(t, backend.StartStep(t.Context(), step, "task"))
	output, err := backend.TailStep(t.Context(), step, "task")
	require.NoError(t, err)
	stepEnv, err := io.ReadAll(output)
	require.NoError(t, err)
	_, err = backend.WaitStep(t.Context(), step, "task")
	require.NoError(t, err)

	assert.False(t, strings.Contains(string(stepEnv), "CHEETAH_AGENT_SECRET="), "local step inherited CHEETAH_AGENT_SECRET")
}
