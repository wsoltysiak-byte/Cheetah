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

package profile_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/wsoltysiak-byte/cheetah/v3/shared/profile"
)

func TestProfileSelection(t *testing.T) {
	for _, tt := range []struct {
		name      string
		primary   *string
		legacy    string
		args      []string
		want      int
		wantError string
	}{
		{name: "empty", primary: new(""), want: 1},
		{name: "whitespace only", primary: new(" \t"), want: 1},
		{name: "normalizes case and whitespace", primary: new(" MAC-M4-PRO-32GB\t"), want: 4},
		{name: "legacy environment", legacy: profile.MacM4Pro32GB, want: 4},
		{name: "primary environment takes precedence", primary: new(profile.MacM4Pro32GB), legacy: "unknown", want: 4},
		{name: "empty primary disables legacy profile", primary: new(""), legacy: profile.MacM4Pro32GB, want: 1},
		{name: "CLI takes precedence over environment", primary: new("unknown"), args: []string{"--profile", profile.MacM4Pro32GB}, want: 4},
		{name: "empty CLI disables environment profile", primary: new(profile.MacM4Pro32GB), args: []string{"--profile="}, want: 1},
		{name: "unknown", primary: new("unknown"), wantError: `unknown profile "unknown" (supported: mac-m4-pro-32gb)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("WOODPECKER_PROFILE", tt.legacy)
			if tt.primary == nil {
				t.Setenv("CHEETAH_PROFILE", "")
				require.NoError(t, os.Unsetenv("CHEETAH_PROFILE"))
			} else {
				t.Setenv("CHEETAH_PROFILE", *tt.primary)
			}

			app := &cli.Command{
				Flags: []cli.Flag{profile.Flag(), &cli.IntFlag{Name: "max-workflows", Value: 1}},
				Action: func(_ context.Context, c *cli.Command) error {
					if err := profile.ApplyAgent(c); err != nil {
						return err
					}
					assert.Equal(t, tt.want, c.Int("max-workflows"))
					if tt.want == 1 {
						assert.False(t, c.IsSet("max-workflows"))
					}
					return nil
				},
				InvalidFlagAccessHandler: func(_ context.Context, _ *cli.Command, name string) {
					t.Errorf("accessed unregistered flag %q", name)
				},
			}
			err := app.Run(t.Context(), append([]string{"agent"}, tt.args...))
			if tt.wantError != "" {
				require.EqualError(t, err, tt.wantError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestProfileFlagNotRegistered(t *testing.T) {
	c := &cli.Command{
		InvalidFlagAccessHandler: func(_ context.Context, _ *cli.Command, name string) {
			t.Errorf("accessed unregistered flag %q", name)
		},
	}
	require.NoError(t, profile.ApplyAgent(c))
	require.NoError(t, profile.ApplyServer(c))
}
