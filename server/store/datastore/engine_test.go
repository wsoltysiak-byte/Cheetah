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
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
	"xorm.io/xorm/schemas"

	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

func TestSQLiteFilePragmas(t *testing.T) {
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}

	for _, tc := range []struct {
		name        string
		connections int
		uri         bool
		query       string
		journal     string
		sync        int
		timeout     int
		cache       int
	}{
		{name: "single connection", connections: 1, journal: "wal", sync: 1, timeout: 5000, cache: -16000},
		{name: "pooled connections", connections: 3, uri: true, query: "_foreign_keys=on", journal: "wal", sync: 1, timeout: 5000, cache: -16000},
		{name: "explicit settings", connections: 2, uri: true, query: "_journal=DELETE&_sync=FULL&_timeout=125&_cache_size=-777", journal: "delete", sync: 2, timeout: 125, cache: -777},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "db.sqlite")
			if tc.uri {
				uri := url.URL{Scheme: "file", Path: filepath.ToSlash(dsn), RawQuery: tc.query}
				dsn = uri.String()
			}

			db, err := NewEngine(&store.Opts{
				Driver: "sqlite3",
				Config: dsn,
				XORM:   store.XORM{MaxOpenConns: tc.connections, MaxIdleConns: tc.connections},
			})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })

			ctx := t.Context()
			pool := db.(*storage).engine.DB()
			for range tc.connections {
				// Keep each connection checked out so the next iteration
				// must open a different physical connection.
				conn, err := pool.Conn(ctx)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, conn.Close()) })

				var journal string
				require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal))
				require.Equal(t, tc.journal, journal)
				for pragma, want := range map[string]int{
					"synchronous":  tc.sync,
					"busy_timeout": tc.timeout,
					"cache_size":   tc.cache,
				} {
					var value int
					require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&value))
					require.Equal(t, want, value, pragma)
				}
				if tc.query == "_foreign_keys=on" {
					var foreignKeys int
					require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys))
					require.Equal(t, 1, foreignKeys)
				}
			}
		})
	}
}

func TestSQLiteSpecialDSNsUnchanged(t *testing.T) {
	for _, dsn := range []string{
		"",
		":memory:",
		":memory:?_foreign_keys=1",
		"file::memory:?cache=shared",
		"file:%3Amemory%3A?cache=shared",
		"file:bench?mode=memory&cache=shared",
		"file:",
		"file:db.sqlite?mode=ro",
		"file:db.sqlite?immutable=1",
		"file:db.sqlite?nolock=1",
		"file:db.sqlite?vfs=unix-none",
		"file:db.sqlite?invalid=%",
		"file:db.sqlite#fragment",
	} {
		require.Equal(t, dsn, sqliteFileDSN(dsn))
	}
}

func testDriverConfig() (driver, config string) {
	driver = "sqlite3"
	config = ":memory:"

	if envx.Get("CHEETAH_DATABASE_DRIVER") != "" {
		driver = envx.Get("CHEETAH_DATABASE_DRIVER")
		config = envx.Get("CHEETAH_DATABASE_DATASOURCE")
	}
	return driver, config
}

// newTestStore creates a new database connection for testing purposes.
// The database driver and connection string are provided by
// environment variables, with fallback to in-memory sqlite.
func newTestStore(t *testing.T, tables ...any) (store *storage, closer func()) {
	engine, err := xorm.NewEngine(testDriverConfig())
	require.NoError(t, err)

	// MaxOpenConns=1 and MaxIdleConns=1 are required for in-memory sqlite:
	// without them the pool drops idle connections, destroying the in-memory
	// schema between calls and breaking migrations.
	engine.SetMaxOpenConns(1)
	engine.SetMaxIdleConns(1)

	for _, table := range tables {
		if err := engine.Sync(table); err != nil {
			t.Error(err)
			t.FailNow()
		}
	}

	return &storage{
		engine: engine,
	}, func() {
		for _, bean := range tables {
			if err := engine.DropIndexes(bean); err != nil {
				t.Error(err)
				t.FailNow()
			}
		}
		if err := engine.DropTables(tables...); err != nil {
			t.Error(err)
			t.FailNow()
		}
		if err := engine.Close(); err != nil {
			t.Error(err)
			t.FailNow()
		}

		dbType := engine.Dialect().URI().DBType
		if dbType == schemas.MYSQL || dbType == schemas.POSTGRES {
			// wait for mysql/postgres to sync ...
			time.Sleep(10 * time.Millisecond)
		}
	}
}
