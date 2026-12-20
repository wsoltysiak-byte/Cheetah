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
	"net/url"
	"strings"

	"github.com/rs/zerolog"
	"xorm.io/xorm"
	xlog "xorm.io/xorm/log"

	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/datastore/migration"
)

type storage struct {
	engine *xorm.Engine
}

const perPage = 50

func NewEngine(opts *store.Opts) (store.Store, error) {
	dsn := opts.Config
	if opts.Driver == "sqlite3" {
		dsn = sqliteFileDSN(dsn)
	}
	engine, err := xorm.NewEngine(opts.Driver, dsn)
	if err != nil {
		return nil, err
	}

	level := xlog.LogLevel(zerolog.GlobalLevel())
	if !opts.XORM.Log {
		level = xlog.LOG_OFF
	}

	logger := newXORMLogger(level)
	engine.SetLogger(logger)
	engine.ShowSQL(opts.XORM.ShowSQL)
	engine.SetMaxOpenConns(opts.XORM.MaxOpenConns)
	engine.SetMaxIdleConns(opts.XORM.MaxIdleConns)
	engine.SetConnMaxLifetime(opts.XORM.ConnMaxLifetime)

	return &storage{
		engine: engine,
	}, nil
}

// sqliteFileDSN sets defaults that go-sqlite3 applies on every physical
// connection, including replacements opened by the pool. An Exec on the engine
// would configure only the connection that happened to run it.
func sqliteFileDSN(dsn string) string {
	name, query, hasQuery := strings.Cut(dsn, "?")
	if name == "" || name == ":memory:" {
		return dsn
	}

	params, err := url.ParseQuery(query)
	if err != nil {
		return dsn // let the driver report malformed DSNs as before
	}
	if uriName, ok := strings.CutPrefix(name, "file:"); ok {
		path, err := url.PathUnescape(uriName)
		mode := params.Get("mode")
		// Leave temporary, in-memory, read-only and nonstandard SQLite opens alone.
		if err != nil || path == "" || path == ":memory:" || mode == "memory" || mode == "ro" ||
			params.Has("immutable") || params.Has("nolock") || params.Has("vfs") || strings.Contains(dsn, "#") {
			return dsn
		}
	}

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

func (s storage) Ping() error {
	return s.engine.Ping()
}

// Migrate old storage or init new one.
func (s storage) Migrate(ctx context.Context, allowLong bool) error {
	return migration.Migrate(ctx, s.engine, allowLong)
}

func (s storage) Close() error {
	return s.engine.Close()
}
