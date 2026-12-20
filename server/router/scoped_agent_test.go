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

//go:build test

package router

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/wsoltysiak-byte/cheetah/v3/server"
	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	manager_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/services/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/permissions"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/datastore"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/token"
)

type scopedAgentFixture struct {
	t        *testing.T
	handler  http.Handler
	store    store.Store
	admin    string // personal token of an instance admin
	member   string // personal token of a non-admin with read access to repo 1 only
	repo     *model.Repo
	other    *model.Repo
	pipeline *model.Pipeline
}

func newScopedAgentFixture(t *testing.T, enabled bool, triggerLimit uint) *scopedAgentFixture {
	gin.SetMode(gin.TestMode)
	cfg := server.Config.Server
	enableSwagger := server.Config.WebUI.EnableSwagger
	admins := server.Config.Permissions.Admins
	t.Cleanup(func() {
		server.Config.Server = cfg
		server.Config.WebUI.EnableSwagger = enableSwagger
		server.Config.Permissions.Admins = admins
	})
	server.Config.Permissions.Admins = permissions.NewAdmins(nil, false)
	server.Config.Server.RootPath = ""
	server.Config.Server.ScopedAgentTokens = enabled
	server.Config.Server.ScopedAgentTriggerRateLimit = triggerLimit
	server.Config.WebUI.EnableSwagger = false

	_forge := forge_mocks.NewMockForge(t)
	// The forge grants nothing beyond the stored permissions.
	_forge.On("Repo", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(nil, errors.New("no access")).Maybe()
	manager := manager_mocks.NewMockManager(t)
	manager.On("ForgeFromRepo", mock.Anything).Return(_forge, nil).Maybe()
	manager.On("ForgeFromUser", mock.Anything).Return(_forge, nil).Maybe()
	server.Config.Services.Manager = manager

	s := datastore.NewTestStore(t)
	admin := &model.User{Login: "admin", ForgeRemoteID: "1", Hash: "admin-hash", Admin: true}
	member := &model.User{Login: "member", ForgeRemoteID: "2", Hash: "member-hash"}
	require.NoError(t, s.CreateUser(admin))
	require.NoError(t, s.CreateUser(member))
	repo := &model.Repo{UserID: admin.ID, Owner: "o", Name: "a", FullName: "o/a", ForgeRemoteID: "1", Visibility: model.VisibilityPrivate}
	other := &model.Repo{UserID: admin.ID, Owner: "o", Name: "b", FullName: "o/b", ForgeRemoteID: "2", Visibility: model.VisibilityPrivate}
	require.NoError(t, s.CreateRepo(repo))
	require.NoError(t, s.CreateRepo(other))
	require.NoError(t, s.PermUpsert(&model.Perm{UserID: member.ID, RepoID: repo.ID, Pull: true, Synced: time.Now().Unix()}))
	pl := &model.Pipeline{RepoID: repo.ID, Status: model.StatusSuccess, Event: model.EventPush, Branch: "main"}
	require.NoError(t, s.CreatePipeline(pl))

	return &scopedAgentFixture{
		t: t, store: s, repo: repo, other: other, pipeline: pl,
		admin: personalToken(t, admin), member: personalToken(t, member),
		handler: Load(http.NotFound, func(c *gin.Context) {
			store.ToContext(c, s)
			c.Next()
		}),
	}
}

func personalToken(t *testing.T, user *model.User) string {
	tok := token.New(token.UserToken)
	tok.Set("user-id", strconv.FormatInt(user.ID, 10))
	signed, err := tok.Sign(user.Hash)
	require.NoError(t, err)
	return signed
}

func (f *scopedAgentFixture) do(method, path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *scopedAgentFixture) createToken(bearer string, repos []int64, scopes ...string) *httptest.ResponseRecorder {
	body, err := json.Marshal(map[string]any{
		"name": "agent", "repos": repos, "scopes": scopes, "expires_at": time.Now().Add(time.Hour).Unix(),
	})
	require.NoError(f.t, err)
	return f.do(http.MethodPost, "/api/user/agent-tokens", bearer, string(body))
}

func (f *scopedAgentFixture) scopedToken(scopes ...string) (raw string, id int64) {
	rec := f.createToken(f.admin, []int64{f.repo.ID}, scopes...)
	require.Equal(f.t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &created))
	return created.Token, created.ID
}

func (f *scopedAgentFixture) repoPath(repo *model.Repo, suffix string) string {
	return "/api/repos/" + strconv.FormatInt(repo.ID, 10) + suffix
}

func (f *scopedAgentFixture) pipelinePath(suffix string) string {
	return f.repoPath(f.repo, "/pipelines/"+strconv.FormatInt(f.pipeline.Number, 10)+suffix)
}

func TestScopedAgentTokenAllowedRoutes(t *testing.T) {
	f := newScopedAgentFixture(t, true, 30)
	raw, _ := f.scopedToken("read", "trigger", "cancel")

	read := f.do(http.MethodGet, f.pipelinePath("/result"), raw, "")
	assert.Equal(t, http.StatusOK, read.Code)
	assert.Contains(t, read.Body.String(), `"pipeline_number":1`)
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, f.repoPath(f.repo, ""), raw, "").Code)

	// The handlers rejecting these bodies proves authorization let them through.
	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), raw, "{").Code, "trigger")
	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.pipelinePath("?event=push"), raw, "").Code, "rerun")
	cancel := f.do(http.MethodPost, f.pipelinePath("/cancel"), raw, "")
	assert.Equal(t, http.StatusBadRequest, cancel.Code)
	assert.Contains(t, cancel.Body.String(), "Cannot cancel")
}

func TestScopedAgentTokenDeniedRoutes(t *testing.T) {
	f := newScopedAgentFixture(t, true, 30)
	all, _ := f.scopedToken("read", "trigger", "cancel")
	readOnly, _ := f.scopedToken("read")

	tests := []struct {
		name, method, path, bearer string
	}{
		{"unlisted repo", http.MethodGet, f.repoPath(f.other, ""), all},
		{"unlisted repo lookup", http.MethodGet, "/api/repos/lookup/o/b", all},
		{"missing repo", http.MethodGet, "/api/repos/999", all},
		{"repo secrets", http.MethodGet, f.repoPath(f.repo, "/secrets"), all},
		{"repo settings", http.MethodPatch, f.repoPath(f.repo, ""), all},
		{"repo delete", http.MethodDelete, f.repoPath(f.repo, ""), all},
		{"pipeline delete", http.MethodDelete, f.pipelinePath(""), all},
		{"pipeline approve", http.MethodPost, f.pipelinePath("/approve"), all},
		{"admin users", http.MethodGet, "/api/users", all},
		{"global secrets", http.MethodGet, "/api/secrets", all},
		{"user profile", http.MethodGet, "/api/user", all},
		{"mint another token", http.MethodPost, "/api/user/agent-tokens", all},
		{"missing trigger scope", http.MethodPost, f.repoPath(f.repo, "/pipelines"), readOnly},
		{"missing rerun scope", http.MethodPost, f.pipelinePath(""), readOnly},
		{"missing cancel scope", http.MethodPost, f.pipelinePath("/cancel"), readOnly},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, http.StatusForbidden, f.do(tt.method, tt.path, tt.bearer, "{}").Code)
		})
	}

	triggerOnly, _ := f.scopedToken("trigger")
	assert.Equal(t, http.StatusForbidden, f.do(http.MethodGet, f.pipelinePath("/result"), triggerOnly, "").Code, "missing read scope")
}

func TestScopedAgentTokenTriggerRateLimit(t *testing.T) {
	f := newScopedAgentFixture(t, true, 2)
	raw, _ := f.scopedToken("trigger")
	other, _ := f.scopedToken("trigger")

	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), raw, "{").Code)
	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.pipelinePath("?event=push"), raw, "").Code)
	limited := f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), raw, "{")
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	retry, err := strconv.Atoi(limited.Header().Get("Retry-After"))
	require.NoError(t, err)
	assert.True(t, retry >= 1 && retry <= 60, "Retry-After %d", retry)
	assert.Equal(t, http.StatusTooManyRequests, f.do(http.MethodPost, f.pipelinePath("?event=push"), raw, "").Code)

	// Budgets are per token, and personal tokens are never limited.
	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), other, "{").Code)
	assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), f.admin, "{").Code)
}

func TestScopedAgentTokenRejectedCredentials(t *testing.T) {
	f := newScopedAgentFixture(t, true, 30)
	path := f.pipelinePath("/result")

	revoked, id := f.scopedToken("read")
	assert.Equal(t, http.StatusOK, f.do(http.MethodGet, path, revoked, "").Code)
	assert.Equal(t, http.StatusNoContent, f.do(http.MethodDelete, "/api/user/agent-tokens/"+strconv.FormatInt(id, 10), f.admin, "").Code)
	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, path, revoked, "").Code)
	assert.Equal(t, http.StatusNotFound, f.do(http.MethodDelete, "/api/user/agent-tokens/"+strconv.FormatInt(id, 10), f.admin, "").Code)

	expired := token.NewScopedAgentToken()
	require.NoError(t, f.store.CreateScopedAgentToken(&model.ScopedAgentToken{
		UserID: f.repo.UserID, Hash: token.ScopedAgentTokenHash(expired), RepoIDs: []int64{f.repo.ID},
		Scopes: []model.ScopedAgentScope{model.ScopedAgentRead}, ExpiresAt: time.Now().Add(-time.Second).Unix(),
	}))
	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, path, expired, "").Code)
	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, path, token.NewScopedAgentToken(), "").Code, "unknown")
}

func TestScopedAgentTokenManagement(t *testing.T) {
	f := newScopedAgentFixture(t, true, 30)
	assert.Equal(t, http.StatusUnauthorized, f.createToken("", []int64{f.repo.ID}, "read").Code)
	assert.Equal(t, http.StatusForbidden, f.createToken(f.member, []int64{f.other.ID}, "read").Code, "repo without access")
	assert.Equal(t, http.StatusForbidden, f.createToken(f.member, []int64{f.repo.ID}, "trigger").Code, "trigger without push")
	assert.Equal(t, http.StatusForbidden, f.createToken(f.member, []int64{999}, "read").Code, "missing repo")
	assert.Equal(t, http.StatusBadRequest, f.createToken(f.member, []int64{f.repo.ID}, "admin").Code, "unknown scope")
	assert.Equal(t, http.StatusBadRequest, f.createToken(f.member, []int64{f.repo.ID}).Code, "no scope")
	assert.Equal(t, http.StatusBadRequest, f.createToken(f.member, nil, "read").Code, "no repos")
	expired := f.do(http.MethodPost, "/api/user/agent-tokens", f.member, `{"repos":[1],"scopes":["read"],"expires_at":1}`)
	assert.Equal(t, http.StatusBadRequest, expired.Code)

	created := f.createToken(f.member, []int64{f.repo.ID}, "read")
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	assert.Contains(t, created.Body.String(), `"token":"cheetah_at_`)

	list := f.do(http.MethodGet, "/api/user/agent-tokens", f.member, "")
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), `"scopes":["read"]`)
	assert.NotContains(t, list.Body.String(), "cheetah_at_", "listing must never return credentials")
	assert.Equal(t, "[]", f.do(http.MethodGet, "/api/user/agent-tokens", f.admin, "").Body.String(), "tokens of other users")

	var tokens []model.ScopedAgentToken
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &tokens))
	require.Len(t, tokens, 1)
	assert.Equal(t, http.StatusNotFound, f.do(http.MethodDelete, "/api/user/agent-tokens/"+strconv.FormatInt(tokens[0].ID, 10), f.admin, "").Code,
		"cannot revoke another user's token")
}

func TestScopedAgentTokensDisabled(t *testing.T) {
	f := newScopedAgentFixture(t, true, 30)
	raw, _ := f.scopedToken("read")
	server.Config.Server.ScopedAgentTokens = false

	assert.Equal(t, http.StatusUnauthorized, f.do(http.MethodGet, f.pipelinePath("/result"), raw, "").Code)
	assert.Equal(t, http.StatusNotFound, f.createToken(f.admin, []int64{f.repo.ID}, "read").Code)
	assert.Equal(t, http.StatusNotFound, f.do(http.MethodGet, "/api/user/agent-tokens", f.admin, "").Code)
}

func TestPersonalTokenUnaffectedByScopedAgentTokens(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			f := newScopedAgentFixture(t, enabled, 1)
			assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/api/user", f.admin, "").Code)
			assert.Equal(t, http.StatusOK, f.do(http.MethodGet, "/api/users", f.admin, "").Code)
			assert.Equal(t, http.StatusOK, f.do(http.MethodGet, f.repoPath(f.other, ""), f.admin, "").Code)
			assert.Equal(t, http.StatusOK, f.do(http.MethodGet, f.pipelinePath("/result"), f.member, "").Code)
			assert.Equal(t, http.StatusNotFound, f.do(http.MethodGet, f.repoPath(f.other, ""), f.member, "").Code)
			for range 3 {
				assert.Equal(t, http.StatusBadRequest, f.do(http.MethodPost, f.repoPath(f.repo, "/pipelines"), f.admin, "{").Code)
			}
		})
	}
}
