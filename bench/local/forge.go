// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package local

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net/http"
	"time"

	"github.com/wsoltysiak-byte/cheetah/v3/bench/pipelines"
	"github.com/wsoltysiak-byte/cheetah/v3/pipeline/frontend/metadata"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/config"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/environment"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/registry"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/secret"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	store_types "github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
)

const eventHeader = "X-Benchmark-Event"

func loadConfigs() (map[string][]byte, error) {
	configs := make(map[string][]byte, 4)
	for _, name := range []string{"a", "b", "c"} {
		data, err := pipelines.Load(name)
		if err != nil {
			return nil, fmt.Errorf("load benchmark workflow %s: %w", name, err)
		}
		configs[name] = data
	}
	configs["c-fail"] = configs["c"]
	return configs, nil
}

type fakeForge struct {
	id                               int64
	commit                           string
	repoFiles                        map[int64][]byte
	hookRepo                         model.Repo
	fileDelay, dirDelay, statusDelay time.Duration
}

var _ forge.Forge = (*fakeForge)(nil)

func (*fakeForge) Name() string { return "benchmark" }
func (*fakeForge) Close() error { return nil }
func (*fakeForge) Config() metadata.Forge {
	return metadata.Forge{Type: "benchmark", URL: forgeURL, Host: "forge.example.test"}
}

func (f *fakeForge) File(ctx context.Context, _ *model.User, r *model.Repo, _ *model.Pipeline, name string) ([]byte, error) {
	if err := delay(ctx, f.fileDelay); err != nil {
		return nil, err
	}
	if data := f.repoFiles[r.ID]; name == ".cheetah.yaml" && data != nil {
		return data, nil
	}
	return nil, &types.ErrConfigNotFound{Configs: []string{name}}
}

func (f *fakeForge) Dir(ctx context.Context, _ *model.User, _ *model.Repo, _ *model.Pipeline, name string) ([]*types.FileMeta, error) {
	if err := delay(ctx, f.dirDelay); err != nil {
		return nil, err
	}
	// The normal config search first probes .cheetah/, then .cheetah.yaml.
	return nil, &types.ErrConfigNotFound{Configs: []string{name}}
}

func (f *fakeForge) Status(ctx context.Context, _ *model.User, _ *model.Repo, _ *model.Pipeline, _ *model.Workflow) error {
	return delay(ctx, f.statusDelay)
}

func (*fakeForge) Netrc(*model.User, *model.Repo) (*model.Netrc, error) {
	return &model.Netrc{}, nil
}

func (f *fakeForge) BranchHead(_ context.Context, _ *model.User, r *model.Repo, branchName string) (*model.Commit, error) {
	if _, ok := f.repoFiles[r.ID]; !ok || branchName != branch {
		return nil, store_types.ErrRecordNotExist
	}
	return &model.Commit{SHA: f.commit, ForgeURL: r.ForgeURL + "/commit/" + f.commit}, nil
}

func (f *fakeForge) Hook(_ context.Context, req *http.Request, _ string) (*model.Repo, *model.Pipeline, error) {
	if req.Header.Get(eventHeader) != "push" {
		return nil, nil, &types.ErrIgnoreEvent{}
	}
	// The production webhook handler has already validated the signed token.
	r := f.hookRepo
	return &r, &model.Pipeline{
		Event: model.EventPush, Commit: f.commit, Branch: branch, Ref: "refs/heads/" + branch,
		Author: r.Owner, Sender: r.Owner, Email: "bench@example.test", Message: "Benchmark webhook probe",
		ForgeURL: r.ForgeURL + "/commit/" + f.commit,
	}, nil
}

func (*fakeForge) Login(context.Context, *types.OAuthRequest) (*model.User, string, error) {
	return nil, "", types.ErrNotImplemented
}

func (*fakeForge) Teams(context.Context, *model.User, *model.ListOptions) ([]*model.Team, error) {
	return nil, types.ErrNotImplemented
}

func (*fakeForge) Repo(context.Context, *model.User, model.ForgeRemoteID, string, string) (*model.Repo, error) {
	return nil, types.ErrNotImplemented
}

func (*fakeForge) Repos(context.Context, *model.User, *model.ListOptions) ([]*model.Repo, error) {
	return nil, types.ErrNotImplemented
}

func (*fakeForge) Activate(context.Context, *model.User, *model.Repo, string) error {
	return types.ErrNotImplemented
}

func (*fakeForge) Deactivate(context.Context, *model.User, *model.Repo, string) error {
	return types.ErrNotImplemented
}

func (*fakeForge) Branches(context.Context, *model.User, *model.Repo, *model.ListOptions) ([]string, error) {
	return []string{branch}, nil
}

func (*fakeForge) PullRequests(context.Context, *model.User, *model.Repo, *model.ListOptions) ([]*model.PullRequest, error) {
	return nil, types.ErrNotImplemented
}

func (*fakeForge) OrgMembership(context.Context, *model.User, string) (*model.OrgPerm, error) {
	return nil, types.ErrNotImplemented
}

func (*fakeForge) Org(context.Context, *model.User, string) (*model.Org, error) {
	return nil, types.ErrNotImplemented
}

func delay(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// A single immutable forge needs neither the production manager's eviction
// loop nor HTTP extensions. Pipeline services still use their production
// implementations, including the path search and database secret lookups.
type manager struct {
	forge       *fakeForge
	publicKey   ed25519.PublicKey
	config      config.Service
	environment environment.Service
	registry    registry.Service
	secret      secret.Service
}

func newManager(db store.Store, f *fakeForge, timeout time.Duration) (services.Manager, error) {
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate benchmark server signature key: %w", err)
	}
	return &manager{
		forge: f, publicKey: publicKey,
		config:      config.NewForge(db, timeout, 1, constant.DefaultConfigOrder, []string{".yaml", ".yml"}),
		environment: environment.Parse(nil),
		registry:    registry.NewDB(db),
		secret:      secret.NewDB(db),
	}, nil
}

func (m *manager) SignaturePublicKey() crypto.PublicKey                 { return m.publicKey }
func (m *manager) SecretService() secret.Service                        { return m.secret }
func (m *manager) SecretServiceFromRepo(*model.Repo) secret.Service     { return m.secret }
func (m *manager) RegistryService() registry.Service                    { return m.registry }
func (m *manager) RegistryServiceFromRepo(*model.Repo) registry.Service { return m.registry }
func (m *manager) ConfigServiceFromRepo(*model.Repo) config.Service     { return m.config }
func (m *manager) EnvironmentService() environment.Service              { return m.environment }
func (m *manager) RemoveForge(int64)                                    {}

func (m *manager) ForgeByID(id int64) (forge.Forge, error) {
	if id != m.forge.id {
		return nil, store_types.ErrRecordNotExist
	}
	return m.forge, nil
}

func (m *manager) ForgeFromUser(u *model.User) (forge.Forge, error) { return m.ForgeByID(u.ForgeID) }

func (m *manager) ForgeFromRepo(r *model.Repo) (forge.Forge, error) { return m.ForgeByID(r.ForgeID) }
