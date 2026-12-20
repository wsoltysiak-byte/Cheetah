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
	"src.techknowlogick.com/xormigrate"
	"xorm.io/xorm"
)

type scopedAgentTokenV036 struct {
	ID        int64    `xorm:"pk autoincr 'id'"`
	UserID    int64    `xorm:"notnull index 'user_id'"`
	Hash      string   `xorm:"notnull unique varchar(64) 'token_hash'"`
	Name      string   `xorm:"notnull varchar(100) 'name'"`
	RepoIDs   []int64  `xorm:"notnull JSON 'repo_ids'"`
	Scopes    []string `xorm:"notnull JSON 'scopes'"`
	CreatedAt int64    `xorm:"notnull 'created_at'"`
	ExpiresAt int64    `xorm:"notnull 'expires_at'"`
	RevokedAt int64    `xorm:"notnull default 0 'revoked_at'"`
}

func (scopedAgentTokenV036) TableName() string { return "scoped_agent_tokens" }

var addScopedAgentTokens = xormigrate.Migration{
	ID: "add-scoped-agent-tokens",
	MigrateSession: func(sess *xorm.Session) error {
		return sess.Sync(new(scopedAgentTokenV036))
	},
}
