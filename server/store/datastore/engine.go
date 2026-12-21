// Copyright 2021 Woodpecker Authors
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

package datastore

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"

	"github.com/rs/zerolog"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/datastore/migration"
	"xorm.io/xorm"
	xlog "xorm.io/xorm/log"
)

type storage struct {
	engine     *xorm.Engine
	readEngine *xorm.Engine
}

var (
	_ store.PipelineCreationStore = (*storage)(nil)
	_ store.WorkflowInitStore     = (*storage)(nil)
)

const perPage = 50

func NewEngine(opts *store.Opts) (store.Store, error) {
	dsn := opts.Config
	var name string
	var params url.Values
	if opts.Driver == "sqlite3" {
		dsn = sqliteFileDSN(dsn)
		name, params = sqliteFileParams(dsn)
	}

	var engine *xorm.Engine
	var err error
	if params != nil {
		engine, err = newSQLiteFileEngine(dsn, params.Get("_temp_store"))
	} else {
		engine, err = xorm.NewEngine(opts.Driver, dsn)
	}
	if err != nil {
		return nil, err
	}
	configureEngine(engine, opts.XORM)

	s := &storage{engine: engine, readEngine: engine}
	if params != nil && sqliteParamIs(params, "_journal", "_journal_mode", "WAL") &&
		!sqliteParamIs(params, "_locking", "_locking_mode", "EXCLUSIVE") {
		if err := s.openSQLiteReadEngine(name, params, opts.XORM); err != nil {
			return nil, errors.Join(err, s.Close())
		}
	}
	return s, nil
}

func configureEngine(engine *xorm.Engine, opts store.XORM) {
	level := xlog.LogLevel(zerolog.GlobalLevel())
	if !opts.Log {
		level = xlog.LOG_OFF
	}

	engine.SetLogger(newXORMLogger(level))
	engine.ShowSQL(opts.ShowSQL)
	engine.SetMaxOpenConns(opts.MaxOpenConns)
	engine.SetMaxIdleConns(opts.MaxIdleConns)
	engine.SetConnMaxLifetime(opts.ConnMaxLifetime)
}

// go-sqlite3 gives the short alias precedence when both keys are present.
func sqliteParamIs(params url.Values, alias, key, value string) bool {
	if params.Has(alias) {
		key = alias
	}
	return strings.EqualFold(params.Get(key), value)
}

func (s *storage) openSQLiteReadEngine(name string, params url.Values, opts store.XORM) error {
	if err := s.engine.Ping(); err != nil {
		return fmt.Errorf("initialize SQLite writer: %w", err)
	}

	var journal string
	if err := s.engine.DB().QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		return fmt.Errorf("check SQLite journal mode: %w", err)
	}
	if !strings.EqualFold(journal, "WAL") {
		return nil
	}

	// The writer initialized WAL. Don't try to change journal mode or acquire
	// a write lock when opening each reader connection.
	params.Del("_journal")
	params.Del("_journal_mode")
	params.Del("_txlock")
	params.Set("_query_only", "1")
	if params.Get("cache") == "shared" {
		params.Set("cache", "private") // shared-cache table locks defeat concurrent reads
	}
	readEngine, err := newSQLiteFileEngine(name+"?"+params.Encode(), params.Get("_temp_store"))
	if err != nil {
		return fmt.Errorf("open SQLite reader: %w", err)
	}
	const (
		minDefaultReaders = 4
		maxDefaultReaders = 16
	)
	opts.MaxOpenConns = max(opts.MaxOpenConns, min(max(runtime.NumCPU(), minDefaultReaders), maxDefaultReaders))
	opts.MaxIdleConns = opts.MaxOpenConns
	configureEngine(readEngine, opts)
	s.readEngine = readEngine
	if err := readEngine.Ping(); err != nil {
		return fmt.Errorf("initialize SQLite reader: %w", err)
	}
	return nil
}

// sqliteFileDSN sets defaults that go-sqlite3 applies on every physical
// connection, including replacements opened by the pool. An Exec on the engine
// would configure only the connection that happened to run it.
func sqliteFileDSN(dsn string) string {
	_, params := sqliteFileParams(dsn)
	if params == nil {
		return dsn
	}
	_, query, hasQuery := strings.Cut(dsn, "?")

	defaults := url.Values{}
	if !params.Has("_journal_mode") && !params.Has("_journal") {
		defaults.Set("_journal_mode", "WAL")
	}
	if !params.Has("_synchronous") && !params.Has("_sync") {
		defaults.Set("_synchronous", "NORMAL")
	}
	if !params.Has("_busy_timeout") && !params.Has("_timeout") {
		defaults.Set("_busy_timeout", "5000")
	}
	if !params.Has("_cache_size") {
		defaults.Set("_cache_size", "-16000")
	}
	if !params.Has("_txlock") {
		defaults.Set("_txlock", "immediate")
	}
	if !params.Has("_temp_store") {
		defaults.Set("_temp_store", "MEMORY")
	}
	if len(defaults) == 0 {
		return dsn
	}
	if !hasQuery {
		return dsn + "?" + defaults.Encode()
	}
	if query == "" {
		return dsn + defaults.Encode()
	}
	return dsn + "&" + defaults.Encode()
}

func sqliteFileParams(dsn string) (string, url.Values) {
	name, query, _ := strings.Cut(dsn, "?")
	if name == "" || name == ":memory:" {
		return "", nil
	}

	params, err := url.ParseQuery(query)
	if err != nil {
		return "", nil // let the driver report malformed DSNs as before
	}
	// Leave temporary, in-memory, read-only and nonstandard SQLite opens alone.
	mode := params.Get("mode")
	if mode == "memory" || mode == "ro" || params.Has("immutable") || params.Has("nolock") || params.Has("vfs") {
		return "", nil
	}
	if uriName, ok := strings.CutPrefix(name, "file:"); ok {
		path, err := url.PathUnescape(uriName)
		if err != nil || path == "" || path == ":memory:" || strings.Contains(dsn, "#") {
			return "", nil
		}
	}
	return name, params
}

func (s storage) Ping() error {
	return s.engine.Ping()
}

// Migrate old storage or init new one.
func (s storage) Migrate(ctx context.Context, allowLong bool) error {
	return migration.Migrate(ctx, s.engine, allowLong)
}

func (s storage) Close() error {
	if s.readEngine != nil && s.readEngine != s.engine {
		return errors.Join(s.readEngine.Close(), s.engine.Close())
	}
	return s.engine.Close()
}
