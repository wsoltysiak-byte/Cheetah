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

package api

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware/session"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/token"
)

type scopedAgentTokenRequest struct {
	Name      string                   `json:"name"`
	RepoIDs   []int64                  `json:"repos"`
	Scopes    []model.ScopedAgentScope `enums:"read,trigger,cancel" json:"scopes"`
	ExpiresAt int64                    `json:"expires_at"`
} //	@name	ScopedAgentTokenRequest

type scopedAgentTokenCreated struct {
	*model.ScopedAgentToken
	Token string `json:"token"`
} //	@name	ScopedAgentTokenCreated

// RequireScopedAgentTokens hides the token endpoints unless CHEETAH_AGENT_TOKENS is enabled.
func RequireScopedAgentTokens(c *gin.Context) {
	if !server.Config.Server.ScopedAgentTokens {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Next()
}

// CreateScopedAgentToken
//
//	@Summary		Create a scoped agent token
//	@Description	Requires CHEETAH_AGENT_TOKENS. The user needs read access to every repo, and push access for trigger or cancel. The credential is only returned here.
//	@Router			/user/agent-tokens [post]
//	@Accept			json
//	@Produce		json
//	@Success		201	{object}	scopedAgentTokenCreated
//	@Failure		400	"invalid repos, scopes, name or expiry"
//	@Failure		403	"missing access to a requested repo"
//	@Tags			User
//	@Param			Authorization	header	string					true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			token			body	scopedAgentTokenRequest	true	"the repos, scopes and expiry (Unix seconds) of the token"
func CreateScopedAgentToken(c *gin.Context) {
	const maxRequestBytes = 16 << 10
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRequestBytes)
	var req scopedAgentTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.String(http.StatusBadRequest, "invalid token request")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	now := time.Now().Unix()
	if len(req.Name) > 100 || len(req.RepoIDs) == 0 || len(req.RepoIDs) > 100 || req.ExpiresAt <= now {
		c.String(http.StatusBadRequest, "provide 1–100 repo IDs, a future expires_at (Unix seconds), and an optional name of at most 100 bytes")
		return
	}
	if len(req.Scopes) == 0 {
		c.String(http.StatusBadRequest, "at least one scope is required")
		return
	}
	for i, scope := range req.Scopes {
		if (scope != model.ScopedAgentRead && scope != model.ScopedAgentTrigger && scope != model.ScopedAgentCancel) || slices.Contains(req.Scopes[:i], scope) {
			c.String(http.StatusBadRequest, "scopes must be distinct: read, trigger, cancel")
			return
		}
	}
	for i, repoID := range req.RepoIDs {
		if repoID <= 0 || slices.Contains(req.RepoIDs[:i], repoID) {
			c.String(http.StatusBadRequest, "repo IDs must be positive and distinct")
			return
		}
	}

	_store := store.FromContext(c)
	user := session.User(c)
	needPush := slices.Contains(req.Scopes, model.ScopedAgentTrigger) || slices.Contains(req.Scopes, model.ScopedAgentCancel)
	for _, repoID := range req.RepoIDs {
		repo, err := _store.GetRepo(repoID)
		if errors.Is(err, types.ErrRecordNotExist) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if err != nil {
			handleDBError(c, err)
			return
		}
		perm, err := session.LoadRepoPermissions(c, user, repo)
		if err != nil {
			_ = c.AbortWithError(http.StatusInternalServerError, err)
			return
		}
		if !perm.Pull || (needPush && !perm.Push) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
	}

	raw := token.NewScopedAgentToken()
	agent := &model.ScopedAgentToken{
		Name: req.Name, UserID: user.ID, Hash: token.ScopedAgentTokenHash(raw),
		RepoIDs: req.RepoIDs, Scopes: req.Scopes, CreatedAt: now, ExpiresAt: req.ExpiresAt,
	}
	if err := _store.CreateScopedAgentToken(agent); err != nil {
		handleDBError(c, err)
		return
	}
	c.JSON(http.StatusCreated, scopedAgentTokenCreated{ScopedAgentToken: agent, Token: raw})
}

// ListScopedAgentTokens
//
//	@Summary		List the scoped agent tokens of the current user
//	@Description	Requires CHEETAH_AGENT_TOKENS. Credentials are never returned.
//	@Router			/user/agent-tokens [get]
//	@Produce		json
//	@Success		200	{array}	ScopedAgentToken
//	@Tags			User
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
func ListScopedAgentTokens(c *gin.Context) {
	agents, err := store.FromContext(c).ListScopedAgentTokens(session.User(c).ID)
	if err != nil {
		handleDBError(c, err)
		return
	}
	c.JSON(http.StatusOK, agents)
}

// RevokeScopedAgentToken
//
//	@Summary		Revoke a scoped agent token of the current user
//	@Description	Requires CHEETAH_AGENT_TOKENS.
//	@Router			/user/agent-tokens/{token_id} [delete]
//	@Success		204
//	@Failure		404	"token not found or already revoked"
//	@Tags			User
//	@Param			Authorization	header	string	true	"Insert your personal access token"	default(Bearer <personal access token>)
//	@Param			token_id		path	int		true	"the token id"
func RevokeScopedAgentToken(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("token_id"), 10, 64)
	if err != nil || id <= 0 {
		c.String(http.StatusBadRequest, "invalid token ID")
		return
	}
	if err := store.FromContext(c).RevokeScopedAgentToken(session.User(c).ID, id, time.Now().Unix()); err != nil {
		handleDBError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
