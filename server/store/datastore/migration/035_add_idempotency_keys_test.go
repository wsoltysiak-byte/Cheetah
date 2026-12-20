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

func TestAddIdempotencyKeys(t *testing.T) {
	engine, closeDB := testDB(t, true)
	defer closeDB()

	sess := engine.NewSession()
	defer sess.Close()
	require.NoError(t, addIdempotencyKeys.MigrateSession(sess))
	require.NoError(t, sess.Commit())

	key := &idempotencyKeyV035{RepoID: 1, UserID: 2, Action: "create", Key: "k", PipelineID: 3, Created: 4}
	_, err := engine.Insert(key)
	require.NoError(t, err)

	// The key is unique per repo, user and action.
	_, err = engine.Insert(&idempotencyKeyV035{RepoID: 1, UserID: 2, Action: "create", Key: "k", PipelineID: 5})
	assert.Error(t, err)
	_, err = engine.Insert(&idempotencyKeyV035{RepoID: 1, UserID: 2, Action: "restart:3", Key: "k", PipelineID: 5})
	assert.NoError(t, err)
}
