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
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
)

func (s storage) CreateScopedAgentToken(agent *model.ScopedAgentToken) error {
	return retryWrite(func() error { return wrapInsert(s.engine.Insert(agent)) })
}

func (s storage) GetScopedAgentToken(hash string) (*model.ScopedAgentToken, error) {
	agent := new(model.ScopedAgentToken)
	return agent, wrapGet(s.readEngine.Where("token_hash = ?", hash).Get(agent))
}

func (s storage) ListScopedAgentTokens(userID int64) ([]*model.ScopedAgentToken, error) {
	agents := []*model.ScopedAgentToken{}
	return agents, s.readEngine.Where("user_id = ?", userID).Desc("id").Find(&agents)
}

func (s storage) RevokeScopedAgentToken(userID, id, revokedAt int64) error {
	return retryWrite(func() error {
		count, err := s.engine.ID(id).Where("user_id = ? AND revoked_at = 0", userID).
			Cols("revoked_at").Update(&model.ScopedAgentToken{RevokedAt: revokedAt})
		if err = wrapUpdate(count, err); err == nil && count == 0 {
			return types.ErrRecordNotExist
		}
		return err
	})
}
