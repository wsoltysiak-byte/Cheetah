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

type idempotencyKeyV035 struct {
	ID         int64  `xorm:"pk autoincr 'id'"`
	RepoID     int64  `xorm:"UNIQUE(s) 'repo_id'"`
	UserID     int64  `xorm:"UNIQUE(s) 'user_id'"`
	Action     string `xorm:"UNIQUE(s) varchar(64) 'action'"`
	Key        string `xorm:"UNIQUE(s) varchar(255) 'request_key'"`
	PipelineID int64  `xorm:"'pipeline_id'"`
	Created    int64  `xorm:"INDEX 'created_at'"`
}

func (idempotencyKeyV035) TableName() string { return "idempotency_keys" }

var addIdempotencyKeys = xormigrate.Migration{
	ID: "add-idempotency-keys",
	MigrateSession: func(sess *xorm.Session) error {
		return sess.Sync(new(idempotencyKeyV035))
	},
}
