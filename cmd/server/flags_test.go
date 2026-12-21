// Copyright 2026 Woodpecker Authors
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

package main

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestSplitWorkflowFlagEnvironment(t *testing.T) {
	const enabled = "CHEETAH_SPLIT_WORKFLOW_NODES"
	const workspace = "CHEETAH_SPLIT_WORKFLOW_SHARED_WORKSPACE"
	const legacyEnabled = "WOODPECKER_SPLIT_WORKFLOW_NODES"
	const legacyWorkspace = "WOODPECKER_SPLIT_WORKFLOW_SHARED_WORKSPACE"
	for _, key := range []string{enabled, workspace, legacyEnabled, legacyWorkspace} {
		unsetEnvForTest(t, key)
	}

	run := func(t *testing.T, wantEnabled bool, wantWorkspace string) {
		t.Helper()
		app := &cli.Command{
			Action: func(_ context.Context, c *cli.Command) error {
				assert.Equal(t, wantEnabled, c.Bool("split-workflow-nodes"))
				assert.Equal(t, wantWorkspace, c.String("split-workflow-shared-workspace"))
				return nil
			},
		}
		for _, flag := range flags {
			switch flag.Names()[0] {
			case "split-workflow-nodes":
				boolFlag, ok := flag.(*cli.BoolFlag)
				require.True(t, ok)
				copy := *boolFlag
				app.Flags = append(app.Flags, &copy)
			case "split-workflow-shared-workspace":
				stringFlag, ok := flag.(*cli.StringFlag)
				require.True(t, ok)
				copy := *stringFlag
				app.Flags = append(app.Flags, &copy)
			}
		}
		require.NoError(t, app.Run(t.Context(), []string{"cheetah-server"}))
	}

	t.Run("default off", func(t *testing.T) { run(t, false, "") })
	t.Run("legacy aliases", func(t *testing.T) {
		t.Setenv(legacyEnabled, "true")
		t.Setenv(legacyWorkspace, "/mnt/legacy")
		run(t, true, "/mnt/legacy")
	})
	t.Run("primary names win", func(t *testing.T) {
		t.Setenv(legacyEnabled, "true")
		t.Setenv(legacyWorkspace, "/mnt/legacy")
		t.Setenv(enabled, "false")
		t.Setenv(workspace, "/mnt/ci")
		run(t, false, "/mnt/ci")
	})
}

func TestServerHardwareProfile(t *testing.T) {
	for _, key := range []string{
		"CHEETAH_PROFILE", "WOODPECKER_PROFILE",
		"CHEETAH_DATABASE_MAX_CONNECTIONS", "WOODPECKER_DATABASE_MAX_CONNECTIONS",
		"CHEETAH_DATABASE_IDLE_CONNECTIONS", "WOODPECKER_DATABASE_IDLE_CONNECTIONS",
	} {
		unsetEnvForTest(t, key)
	}

	const macProfile = "mac-m4-pro-32gb"
	for _, tt := range []struct {
		name     string
		args     []string
		env      map[string]string
		wantOpen int
		wantErr  string
	}{
		{name: "no profile", wantOpen: 100},
		{name: "Mac profile", args: []string{"--profile", macProfile}, wantOpen: 4},
		{
			name:     "explicit CLI flag",
			args:     []string{"--profile", macProfile, "--db-max-open-connections", "0"},
			wantOpen: 0,
		},
		{
			name:     "explicit environment variable",
			env:      map[string]string{"WOODPECKER_PROFILE": macProfile, "CHEETAH_DATABASE_MAX_CONNECTIONS": "9"},
			wantOpen: 9,
		},
		{
			name:    "unknown profile",
			args:    []string{"--profile", "unknown"},
			wantErr: `unknown profile "unknown" (supported: mac-m4-pro-32gb)`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			app := genApp()
			// Isolate the real flags used by the profile from other CLI runs.
			var profileFlags []cli.Flag
			for _, flag := range app.Flags {
				switch flag.Names()[0] {
				case "profile":
					profileFlags = append(profileFlags, flag)
				case "db-max-open-connections", "db-max-idle-connections":
					intFlag, ok := flag.(*cli.IntFlag)
					require.True(t, ok)
					copy := *intFlag
					profileFlags = append(profileFlags, &copy)
				}
			}
			app.Flags = profileFlags
			app.Action = func(_ context.Context, c *cli.Command) error {
				require.Empty(t, tt.wantErr, "startup must stop on an invalid profile")
				assert.Equal(t, tt.wantOpen, c.Int("db-max-open-connections"))
				assert.Equal(t, 2, c.Int("db-max-idle-connections"))
				return nil
			}
			err := app.Run(t.Context(), append([]string{"cheetah-server"}, tt.args...))
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDatasourceDefaultValue(t *testing.T) {
	t.Run("outside container", func(t *testing.T) {
		unsetEnvForTest(t, "CHEETAH_IN_CONTAINER")
		assert.Equal(t, "cheetah.sqlite", datasourceDefaultValue())
	})

	t.Run("inside container", func(t *testing.T) {
		t.Setenv("CHEETAH_IN_CONTAINER", "true")
		assert.Equal(t, "/var/lib/cheetah/cheetah.sqlite", datasourceDefaultValue())
	})

	t.Run("inside container with empty value still counts as set", func(t *testing.T) {
		// LookupEnv reports an empty-but-present var as found
		t.Setenv("CHEETAH_IN_CONTAINER", "")
		assert.Equal(t, "/var/lib/cheetah/cheetah.sqlite", datasourceDefaultValue())
	})
}

func TestGetFirstNonEmptyEnvVar(t *testing.T) {
	t.Run("returns first set non-empty var", func(t *testing.T) {
		t.Setenv("WP_TEST_A", "")
		t.Setenv("WP_TEST_B", "value-b")
		t.Setenv("WP_TEST_C", "value-c")
		assert.Equal(t, "value-b", getFirstNonEmptyEnvVar("WP_TEST_A", "WP_TEST_B", "WP_TEST_C"))
	})

	t.Run("returns empty when all unset or empty", func(t *testing.T) {
		t.Setenv("WP_TEST_A", "")
		t.Setenv("WP_TEST_B", "")
		assert.Empty(t, getFirstNonEmptyEnvVar("WP_TEST_A", "WP_TEST_B"))
	})

	t.Run("no args", func(t *testing.T) {
		assert.Empty(t, getFirstNonEmptyEnvVar())
	})
}

// unsetEnvForTest removes an env var and returns a function that restores its
// previous value. Needed because t.Setenv cannot represent an *absent* var.
func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	prev, had := os.LookupEnv(key)
	require.NoError(t, os.Unsetenv(key))
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, prev) //nolint:usetesting
		} else {
			_ = os.Unsetenv(key)
		}
	})
}
