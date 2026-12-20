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

package datastore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
)

func TestScopedAgentTokens(t *testing.T) {
	store, closer := newTestStore(t, new(model.ScopedAgentToken))
	defer closer()

	first := &model.ScopedAgentToken{
		UserID: 1, Hash: "first", Name: "ci", RepoIDs: []int64{3, 4},
		Scopes: []model.ScopedAgentScope{model.ScopedAgentRead, model.ScopedAgentCancel}, CreatedAt: 10, ExpiresAt: 20,
	}
	second := &model.ScopedAgentToken{UserID: 1, Hash: "second", RepoIDs: []int64{3}, Scopes: []model.ScopedAgentScope{model.ScopedAgentTrigger}}
	foreign := &model.ScopedAgentToken{UserID: 2, Hash: "foreign", RepoIDs: []int64{3}, Scopes: []model.ScopedAgentScope{model.ScopedAgentRead}}
	for _, token := range []*model.ScopedAgentToken{first, second, foreign} {
		require.NoError(t, store.CreateScopedAgentToken(token))
	}
	assert.Error(t, store.CreateScopedAgentToken(&model.ScopedAgentToken{UserID: 3, Hash: "first"}), "duplicate hash")

	got, err := store.GetScopedAgentToken("first")
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = store.GetScopedAgentToken("missing")
	assert.ErrorIs(t, err, types.ErrRecordNotExist)

	list, err := store.ListScopedAgentTokens(1)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []int64{second.ID, first.ID}, []int64{list[0].ID, list[1].ID})

	assert.ErrorIs(t, store.RevokeScopedAgentToken(2, first.ID, 30), types.ErrRecordNotExist, "other user's token")
	require.NoError(t, store.RevokeScopedAgentToken(1, first.ID, 30))
	assert.ErrorIs(t, store.RevokeScopedAgentToken(1, first.ID, 40), types.ErrRecordNotExist, "already revoked")
	got, err = store.GetScopedAgentToken("first")
	require.NoError(t, err)
	assert.EqualValues(t, 30, got.RevokedAt)
}
