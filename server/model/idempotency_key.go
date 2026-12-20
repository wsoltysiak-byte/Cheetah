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

import "time"

const (
	// IdempotencyKeyTTL is how long a trigger key replays its original pipeline.
	IdempotencyKeyTTL = 24 * time.Hour
	// IdempotencyKeyMaxLength is the maximum length of an Idempotency-Key header in bytes.
	IdempotencyKeyMaxLength = 255
)

// IdempotencyKey records the pipeline started by a trigger request carrying an
// Idempotency-Key header. A key is scoped to the repo, the user and the action.
type IdempotencyKey struct {
	ID         int64  `xorm:"pk autoincr 'id'"`
	RepoID     int64  `xorm:"UNIQUE(s) 'repo_id'"`
	UserID     int64  `xorm:"UNIQUE(s) 'user_id'"`
	Action     string `xorm:"UNIQUE(s) varchar(64) 'action'"`
	Key        string `xorm:"UNIQUE(s) varchar(255) 'request_key'"`
	PipelineID int64  `xorm:"'pipeline_id'"`
	Created    int64  `xorm:"INDEX 'created_at'"`
}

// TableName return database table name for xorm.
func (IdempotencyKey) TableName() string {
	return "idempotency_keys"
}
