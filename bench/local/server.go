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

// Package local runs Cheetah's benchmark against a loopback-only server and a
// host agent. Only the embedded benchmark workflows may run on this agent.
package local

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3" // Register SQLite for the benchmark without requiring the server's sqlite build tag.
	"github.com/wsoltysiak-byte/cheetah/v3/bench/fixtures"
	"github.com/wsoltysiak-byte/cheetah/v3/server"
	"github.com/wsoltysiak-byte/cheetah/v3/server/cache"
	"github.com/wsoltysiak-byte/cheetah/v3/server/logging"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/pubsub/memory"
	"github.com/wsoltysiak-byte/cheetah/v3/server/queue"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router"
	"github.com/wsoltysiak-byte/cheetah/v3/server/router/middleware"
	"github.com/wsoltysiak-byte/cheetah/v3/server/scheduler"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/permissions"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/datastore"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/token"
)

const (
	ownerName         = "benchmark"
	branch            = "main"
	forgeURL          = "https://forge.example.test"
	readHeaderTimeout = 5 * time.Second
)

// Options configures the local server. Dir, when set, is the parent directory
// for the disposable SQLite database, Git fixture, and Go cache directories.
// Concurrency is the number of agent workflow slots; its default is one.
type Options struct {
	Dir         string
	FileDelay   time.Duration
	DirDelay    time.Duration
	StatusDelay time.Duration
	Concurrency int
}

// Server is the running benchmark environment. Close releases its resources.
type Server struct {
	URL     string
	Token   string
	RepoIDs map[string]int64

	hookToken string
	close     func() error
}

// Cheetah's server configuration is process-global.
var serverLock sync.Mutex

func Start(ctx context.Context, opts Options) (*Server, error) {
	return start(ctx, opts, false, "")
}

func start(ctx context.Context, opts Options, scopedAgentTokens bool, goBuildCache string) (_ *Server, err error) {
	if !serverLock.TryLock() {
		return nil, errors.New("a local benchmark server is already running")
	}
	cleanup := []func() error{func() error { serverLock.Unlock(); return nil }}
	s := &Server{RepoIDs: make(map[string]int64, 4)}
	s.close = sync.OnceValue(func() error {
		var err error
		for _, closeResource := range slices.Backward(cleanup) {
			if closeErr := closeResource(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
		return err
	})
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close())
		}
	}()

	parent := opts.Dir
	if parent == "" {
		parent = os.TempDir()
	} else if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("create benchmark workspace parent: %w", err)
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "cheetah-bench-")
	if err != nil {
		return nil, fmt.Errorf("create benchmark workspace: %w", err)
	}
	cleanup = append(cleanup, func() error { return os.RemoveAll(dir) })

	dbPath := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(dir, "cheetah.sqlite"))}
	db, err := datastore.NewEngine(&store.Opts{
		Driver: "sqlite3",
		Config: dbPath.String(),
		XORM:   store.XORM{MaxOpenConns: 1, MaxIdleConns: 1},
	})
	if err != nil {
		return nil, fmt.Errorf("open benchmark SQLite database: %w", err)
	}
	cleanup = append(cleanup, db.Close)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("connect to benchmark SQLite database (local mode requires CGO_ENABLED=1): %w", err)
	}
	if err := db.Migrate(ctx, true); err != nil {
		return nil, fmt.Errorf("migrate benchmark SQLite database: %w", err)
	}

	fixturePath, commit, err := fixtures.Create(ctx, filepath.Join(dir, "fixture"))
	if err != nil {
		return nil, fmt.Errorf("create benchmark Git fixture: %w", err)
	}
	f, err := s.seed(db, fixturePath, commit, opts)
	if err != nil {
		return nil, err
	}
	manager, err := newManager(db, f, max(time.Minute, opts.DirDelay+opts.FileDelay+time.Second))
	if err != nil {
		return nil, err
	}

	var lc net.ListenConfig
	httpListener, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for benchmark HTTP API: %w", err)
	}
	s.URL = "http://" + httpListener.Addr().String()

	queueCtx, stopQueue := context.WithCancelCause(ctx)
	cleanup = append(cleanup, func() error { stopQueue(nil); return nil })
	q, err := queue.New(queueCtx, queue.Config{Backend: queue.TypeMemory, Store: db})
	if err != nil {
		_ = httpListener.Close()
		return nil, err
	}

	original := server.Config
	cleanup = append(cleanup, func() error { server.Config = original; return nil })
	server.Config.Services.Scheduler = scheduler.NewScheduler(queueCtx, db, q, memory.New())
	server.Config.Services.Logs = logging.New()
	server.Config.Services.LogStore = db
	server.Config.Services.Membership = cache.NewMembershipService(db)
	server.Config.Services.Manager = manager
	server.Config.Server.Host = s.URL
	server.Config.Server.WebhookHost = s.URL
	server.Config.Server.WebhookSyncTimeout = 0
	server.Config.Server.AgentToken = model.GenerateNewAgentToken()
	server.Config.Server.ScopedAgentTokens = original.Server.ScopedAgentTokens || scopedAgentTokens
	server.Config.Server.JWTSecret = rand.Text()
	server.Config.Pipeline.DefaultClonePlugin = constant.DefaultClonePlugin
	server.Config.Pipeline.TrustedClonePlugins = constant.TrustedClonePlugins
	server.Config.Pipeline.DefaultApprovalMode = model.RequireApprovalNone
	server.Config.Pipeline.DefaultTimeout = 60
	server.Config.Pipeline.MaxTimeout = 60
	server.Config.Permissions.Open = true
	server.Config.Permissions.Admins = permissions.NewAdmins(nil, false)
	server.Config.Permissions.Orgs = permissions.NewOrgs(nil)
	server.Config.Permissions.OwnersAllowlist = permissions.NewOwnersAllowlist(nil)

	stopAgent, err := startAgent(ctx, db, dir, fixturePath, commit, goBuildCache, max(1, opts.Concurrency))
	if err != nil {
		_ = httpListener.Close()
		return nil, err
	}
	cleanup = append(cleanup, stopAgent)

	httpServer := &http.Server{
		Handler:           router.Load(http.NotFound, middleware.Version, middleware.Store(db)),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	httpDone := make(chan error, 1)
	go func() { httpDone <- httpServer.Serve(httpListener) }()
	cleanup = append(cleanup, func() error {
		// Drain requests before closing their dependencies, even after a benchmark timeout.
		err := httpServer.Shutdown(context.WithoutCancel(ctx))
		if serveErr := <-httpDone; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		return err
	})
	return s, nil
}

func (s *Server) Close() error { return s.close() }

// Webhook sends a push probe through the real webhook handler for repo a. It
// returns that repository's pipeline number once the handler accepts the run.
func (s *Server) Webhook(ctx context.Context) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+"/api/hook", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.hookToken)
	req.Header.Set(eventHeader, "push")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("benchmark webhook: %s", resp.Status)
	}
	var receipt struct {
		Number int64 `json:"number"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&receipt); err != nil {
		return 0, fmt.Errorf("decode benchmark webhook response: %w", err)
	}
	if receipt.Number == 0 {
		return 0, errors.New("benchmark webhook did not create a pipeline")
	}
	return receipt.Number, nil
}

func (s *Server) seed(db store.Store, fixturePath, commit string, opts Options) (*fakeForge, error) {
	fm := &model.Forge{Type: model.ForgeTypeGitea, URL: forgeURL}
	if err := db.ForgeCreate(fm); err != nil {
		return nil, fmt.Errorf("create benchmark forge: %w", err)
	}
	owner := &model.User{
		ForgeID: fm.ID, ForgeRemoteID: "benchmark", Login: ownerName,
		Email: "bench@example.test", Admin: true, Hash: rand.Text(),
	}
	if err := db.CreateUser(owner); err != nil {
		return nil, fmt.Errorf("create benchmark user: %w", err)
	}
	userToken := token.New(token.UserToken)
	userToken.Set("user-id", strconv.FormatInt(owner.ID, 10))
	var err error
	s.Token, err = userToken.Sign(owner.Hash)
	if err != nil {
		return nil, err
	}

	f := &fakeForge{
		id: fm.ID, commit: commit, repoFiles: make(map[int64][]byte, 4),
		fileDelay: opts.FileDelay, dirDelay: opts.DirDelay, statusDelay: opts.StatusDelay,
	}
	configs, err := loadConfigs()
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"a", "b", "c", "c-fail"} {
		fullName := owner.Login + "/" + name
		repo := &model.Repo{
			ForgeID: fm.ID, ForgeRemoteID: model.ForgeRemoteID(name),
			UserID: owner.ID, OrgID: owner.OrgID, Owner: owner.Login, Name: name, FullName: fullName,
			ForgeURL: forgeURL + "/" + fullName, Clone: fixturePath, Branch: branch,
			IsActive: true, Visibility: model.VisibilityPrivate, RequireApproval: model.RequireApprovalNone,
			WebhookSecret: rand.Text(),
		}
		if err := db.CreateRepo(repo); err != nil {
			return nil, fmt.Errorf("create benchmark repo %s: %w", name, err)
		}
		s.RepoIDs[name] = repo.ID
		f.repoFiles[repo.ID] = configs[name]
		if name == "a" {
			f.hookRepo = *repo
			t := token.New(token.HookToken)
			t.Set("forge-id", strconv.FormatInt(fm.ID, 10))
			t.Set("repo-forge-remote-id", string(repo.ForgeRemoteID))
			s.hookToken, err = t.Sign(repo.WebhookSecret)
			if err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}
