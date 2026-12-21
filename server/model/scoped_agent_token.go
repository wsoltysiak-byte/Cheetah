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

package model

type ScopedAgentScope string

const (
	ScopedAgentRead    ScopedAgentScope = "read"
	ScopedAgentTrigger ScopedAgentScope = "trigger"
	ScopedAgentCancel  ScopedAgentScope = "cancel"
)

// ScopedAgentToken records a user's delegated API access. Only the hash of
// the credential is stored; timestamps are Unix seconds.
type ScopedAgentToken struct {
	ID        int64              `json:"id"                   xorm:"pk autoincr 'id'"`
	UserID    int64              `json:"user_id"              xorm:"notnull index 'user_id'"`
	Hash      string             `json:"-"                    xorm:"notnull unique varchar(64) 'token_hash'"`
	Name      string             `json:"name"                 xorm:"notnull varchar(100) 'name'"`
	RepoIDs   []int64            `json:"repos"                xorm:"notnull JSON 'repo_ids'"`
	Scopes    []ScopedAgentScope `json:"scopes"               xorm:"notnull JSON 'scopes'"`
	CreatedAt int64              `json:"created_at"           xorm:"notnull 'created_at'"`
	ExpiresAt int64              `json:"expires_at"           xorm:"notnull 'expires_at'"`
	RevokedAt int64              `json:"revoked_at,omitempty" xorm:"notnull default 0 'revoked_at'"`
} //	@name	ScopedAgentToken

func (ScopedAgentToken) TableName() string { return "scoped_agent_tokens" }
