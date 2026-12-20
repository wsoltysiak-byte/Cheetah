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

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

type availableBackend struct {
	types.Backend
	available bool
}

func (b availableBackend) IsAvailable(context.Context) bool { return b.available }

func TestBackendSelection(t *testing.T) {
	for _, want := range []string{"kubernetes", "docker", "local"} {
		t.Run(want, func(t *testing.T) {
			choices := make([]types.Backend, 0, len(backends))
			for _, b := range backends {
				choices = append(choices, availableBackend{Backend: b, available: b.Name() == want || b.Name() == "microsandbox"})
			}
			selected, err := backend.FindBackend(t.Context(), choices, "auto-detect")
			require.NoError(t, err)
			require.Equal(t, want, selected.Name())
		})
	}
	selected, err := backend.FindBackend(t.Context(), backends, "microsandbox")
	require.NoError(t, err)
	require.Equal(t, "microsandbox", selected.Name())
}
