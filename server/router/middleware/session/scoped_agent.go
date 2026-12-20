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

package session

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/token"
)

const scopedAgentContextKey = "scopedAgentToken"

func ScopedAgent(c *gin.Context) *model.ScopedAgentToken {
	value, _ := c.Get(scopedAgentContextKey)
	agent, _ := value.(*model.ScopedAgentToken)
	return agent
}

func setScopedAgent(c *gin.Context, raw string) {
	if !server.Config.Server.ScopedAgentTokens {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	_store := store.FromContext(c)
	agent, err := _store.GetScopedAgentToken(token.ScopedAgentTokenHash(raw))
	if err != nil {
		abortScopedAgentAuth(c, err)
		return
	}
	if agent.RevokedAt != 0 || agent.ExpiresAt <= time.Now().Unix() {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	user, err := _store.GetUser(agent.UserID)
	if err != nil {
		abortScopedAgentAuth(c, err)
		return
	}

	// Authorize before exposing the owner in context to any other middleware.
	if !slices.Contains(agent.Scopes, scopedAgentRouteScope(c)) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Set(scopedAgentContextKey, agent)
	c.Set("user", user)
	c.Next()
}

func abortScopedAgentAuth(c *gin.Context, err error) {
	if errors.Is(err, types.ErrRecordNotExist) {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	_ = c.AbortWithError(http.StatusInternalServerError, err)
}

// Allow only these registered route patterns. New routes (including routes
// outside /api) are denied by default, regardless of the owner's role.
// SetRepo separately binds the authorized operation to an allowed repo ID.
func scopedAgentRouteScope(c *gin.Context) model.ScopedAgentScope {
	path, ok := strings.CutPrefix(c.FullPath(), server.Config.Server.RootPath+"/api/repos/")
	if !ok {
		return ""
	}
	switch c.Request.Method {
	case http.MethodGet:
		switch path {
		case "lookup/*repo_full_name", ":repo_id", ":repo_id/pipelines", ":repo_id/pipelines/:pipeline_number",
			":repo_id/pipelines/:pipeline_number/result", ":repo_id/logs/:pipeline_number/:step_id",
			":repo_id/logs/:pipeline_number/:step_id/download":
			return model.ScopedAgentRead
		}
	case http.MethodPost:
		switch path {
		case ":repo_id/pipelines", ":repo_id/pipelines/:pipeline_number":
			return model.ScopedAgentTrigger
		case ":repo_id/pipelines/:pipeline_number/cancel":
			return model.ScopedAgentCancel
		}
	}
	return ""
}
