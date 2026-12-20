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

type repoV033 struct {
	ID     int64  `xorm:"pk autoincr 'id'"`
	Name   string `xorm:"name"`
	Config string `xorm:"config_path"`
}

func (repoV033) TableName() string { return "repos" }

type repoV034 struct {
	ID             int64  `xorm:"pk autoincr 'id'"`
	Name           string `xorm:"name"`
	Config         string `xorm:"config_path"`
	LastConfigPath string `xorm:"last_config_path"`
}

func (repoV034) TableName() string { return "repos" }

func TestAddRepoLastConfigPath(t *testing.T) {
	engine, closeDB := testDB(t, true)
	defer closeDB()

	require.NoError(t, engine.Sync(new(repoV033)))
	_, err := engine.Insert(&repoV033{Name: "repo", Config: "ci/custom.yml"})
	require.NoError(t, err)

	sess := engine.NewSession()
	defer sess.Close()
	require.NoError(t, addRepoLastConfigPath.MigrateSession(sess))
	require.NoError(t, sess.Commit())

	var repos []*repoV034
	require.NoError(t, engine.Find(&repos))
	require.Len(t, repos, 1)
	assert.Equal(t, "repo", repos[0].Name)
	assert.Equal(t, "ci/custom.yml", repos[0].Config)
	assert.Empty(t, repos[0].LastConfigPath)
}
