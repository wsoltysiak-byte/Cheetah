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

package split

import (
	"testing"

	"github.com/stretchr/testify/require"
	backend_types "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/builder"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
)

func TestExpandRejectsInvalidGraph(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, wantErr string
		steps         []*backend_types.Step
	}{
		{"cycle", "step dependency cycle", []*backend_types.Step{
			{Name: "a", OnSuccess: true, DependsOn: []string{"b"}},
			{Name: "b", OnSuccess: true, DependsOn: []string{"a"}},
			{Name: "independent", OnSuccess: true},
		}},
		{"missing", `step "a" depends on missing step "b"`, []*backend_types.Step{
			{Name: "a", OnSuccess: true, DependsOn: []string{"b"}},
		}},
		{"duplicate", `duplicate step "a"`, []*backend_types.Step{
			{Name: "a", OnSuccess: true},
			{Name: "a", OnSuccess: true, DependsOn: []string{"a"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := Config{Enabled: true, SharedWorkspace: "/shared"}
			item := &builder.Item{
				Workflow: &builder.Workflow{Name: "ci"},
				Config:   &backend_types.Config{Stages: []*backend_types.Stage{{Steps: tc.steps}}},
			}
			items, rows, err := cfg.Expand([]*builder.Item{item}, []*model.Workflow{{Name: "ci"}}, func(*builder.Item) bool { return true })
			require.ErrorContains(t, err, `workflow "ci": `+tc.wantErr)
			require.Nil(t, items)
			require.Nil(t, rows)
		})
	}
}

func TestConfigSharedWorkspace(t *testing.T) {
	t.Parallel()
	require.NoError(t, (Config{}).Validate())
	require.NoError(t, (Config{Enabled: true, SharedWorkspace: "/mnt/nfs/ci"}).Validate())
	for _, root := range []string{"", "relative", "/", "/mnt/..", "/shared:/mnt"} {
		require.ErrorContains(t, (Config{Enabled: true, SharedWorkspace: root}).Validate(), "split-workflow-shared-workspace")
	}
}
