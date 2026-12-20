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

package migration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddScopedAgentTokens(t *testing.T) {
	engine, closeDB := testDB(t, true)
	defer closeDB()

	sess := engine.NewSession()
	defer sess.Close()
	require.NoError(t, addScopedAgentTokens.MigrateSession(sess))
	require.NoError(t, sess.Commit())

	token := &scopedAgentTokenV036{UserID: 1, Hash: "h", RepoIDs: []int64{2, 3}, Scopes: []string{"read"}, ExpiresAt: 4}
	_, err := engine.Insert(token)
	require.NoError(t, err)

	got := new(scopedAgentTokenV036)
	ok, err := engine.ID(token.ID).Get(got)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []int64{2, 3}, got.RepoIDs)
	assert.Equal(t, []string{"read"}, got.Scopes)
	assert.Zero(t, got.RevokedAt)

	// Credential hashes are unique.
	_, err = engine.Insert(&scopedAgentTokenV036{UserID: 5, Hash: "h", RepoIDs: []int64{1}, Scopes: []string{"read"}})
	assert.Error(t, err)
}
