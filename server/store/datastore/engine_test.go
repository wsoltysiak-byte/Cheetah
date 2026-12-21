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
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store"
	"github.com/wsoltysiak-byte/cheetah/v3/server/store/types"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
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
		tempStore   int
	}{
		{name: "single connection", connections: 1, journal: "wal", sync: 1, timeout: 5000, cache: -16000, tempStore: 2},
		{name: "pooled connections", connections: 3, uri: true, query: "_foreign_keys=on", journal: "wal", sync: 1, timeout: 5000, cache: -16000, tempStore: 2},
		{name: "explicit settings", connections: 2, uri: true, query: "_journal=DELETE&_sync=FULL&_timeout=125&_cache_size=-777&_temp_store=FILE", journal: "delete", sync: 2, timeout: 125, cache: -777, tempStore: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "db.sqlite")
			if tc.uri {
				uri := url.URL{Scheme: "file", Path: filepath.ToSlash(dsn), RawQuery: tc.query}
				dsn = uri.String()
			}

			s := openSQLiteTestStore(t, dsn, tc.connections)
			ctx := t.Context()
			pool := s.engine.DB()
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
					"temp_store":   tc.tempStore,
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

func TestSQLiteReadPool(t *testing.T) {
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}
	path := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(t.TempDir(), "db #1.sqlite")), RawQuery: "cache=shared&_query_only=0"}
	s := openSQLiteTestStore(t, path.String(), 1)
	require.NotSame(t, s.engine, s.readEngine)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	writer, reader := s.engine.DB(), s.readEngine.DB()
	require.Equal(t, min(max(runtime.NumCPU(), 4), 16), reader.Stats().MaxOpenConnections)
	require.NoError(t, s.engine.Sync(new(model.LogEntry)))

	step := &model.Step{ID: 1}
	require.NoError(t, s.LogAppend(ctx, step, []*model.LogEntry{{StepID: step.ID, Line: 0}}))

	tx := s.engine.NewSession().Context(ctx)
	defer tx.Close()
	require.NoError(t, tx.Begin())
	_, err := tx.Insert(&model.LogEntry{StepID: step.ID, Line: 1})
	require.NoError(t, err)

	// A session is holding the only writer connection. Keep one reader checked
	// out as well: LogFind must make progress on another reader, not the writer.
	conn, err := reader.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	for pragma, want := range map[string]int{
		"query_only":   1,
		"busy_timeout": 5000,
		"cache_size":   -16000,
		"temp_store":   2,
	} {
		var value int
		require.NoError(t, conn.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&value))
		require.Equal(t, want, value, pragma)
	}
	entries, err := s.LogFind(ctx, step)
	require.NoError(t, err)
	require.Len(t, entries, 1, "readers see only committed rows")

	require.NoError(t, tx.Commit())
	entries, err = s.LogFind(ctx, step)
	require.NoError(t, err)
	require.Len(t, entries, 2)

	_, err = conn.ExecContext(ctx, "DELETE FROM log_entries")
	require.Error(t, err, "the reader pool must reject writes")
	require.NoError(t, conn.Close())
	require.NoError(t, s.Close())
	require.Error(t, reader.PingContext(ctx))
	require.Error(t, writer.PingContext(ctx))
}

func TestSQLiteNoReadPool(t *testing.T) {
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}
	dir := t.TempDir()
	for _, query := range []string{
		"mode=memory",
		"mode=ro",
		"immutable=1",
		"nolock=1",
		"vfs=unix-none",
		"_journal_mode=DELETE",
		"_journal_mode=WAL&_journal=TRUNCATE",
		"_locking_mode=EXCLUSIVE",
	} {
		t.Run(query, func(t *testing.T) {
			path := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(dir, "db.sqlite")), RawQuery: query}
			s := openSQLiteTestStore(t, path.String(), 1)
			require.Same(t, s.engine, s.readEngine)
		})
	}
	t.Run("memory", func(t *testing.T) {
		s := openSQLiteTestStore(t, ":memory:", 1)
		require.Same(t, s.engine, s.readEngine)
	})
}

func TestSQLiteTransactionLock(t *testing.T) {
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}
	for _, lock := range []string{"immediate (default)", "deferred (explicit)"} {
		t.Run(lock, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "db.sqlite") + "?_busy_timeout=0"
			deferred := lock == "deferred (explicit)"
			if deferred {
				dsn += "&_txlock=deferred"
			}
			s := openSQLiteTestStore(t, dsn, 2)

			first := s.engine.NewSession()
			defer first.Close()
			require.NoError(t, first.Begin())

			second := s.engine.NewSession()
			defer second.Close()
			err := second.Begin()
			if deferred {
				require.NoError(t, err, "explicit deferred transactions should acquire no write lock at BEGIN")
			} else {
				require.ErrorIs(t, wrapUpdate(0, err), types.ErrDatabaseLocked, "the default acquires the write lock at BEGIN")
			}
		})
	}
}

func TestSQLiteConcurrentTransactions(t *testing.T) {
	if !SupportedDriver("sqlite3") {
		t.Skip("requires the sqlite driver")
	}
	const writers = 8
	s := openSQLiteTestStore(t, filepath.Join(t.TempDir(), "db.sqlite"), writers)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	writer, reader := s.engine.DB(), s.readEngine.DB()
	_, err := writer.ExecContext(ctx, "CREATE TABLE counter (value INTEGER NOT NULL)")
	require.NoError(t, err)
	_, err = writer.ExecContext(ctx, "INSERT INTO counter VALUES (0)")
	require.NoError(t, err)

	increment := func() (err error) {
		tx, err := writer.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() {
			if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
				err = errors.Join(err, rollbackErr)
			}
		}()
		var value int
		if err := tx.QueryRowContext(ctx, "SELECT value FROM counter").Scan(&value); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE counter SET value = ?", value+1); err != nil {
			return err
		}
		return tx.Commit()
	}

	start := make(chan struct{})
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			<-start
			errs <- increment()
		})
	}
	close(start)
	wg.Wait()
	for range writers {
		require.NoError(t, <-errs, "read-then-write transactions must wait rather than fail on lock upgrade")
	}
	var value int
	require.NoError(t, reader.QueryRowContext(ctx, "SELECT value FROM counter").Scan(&value))
	require.Equal(t, writers, value)
}

func openSQLiteTestStore(t *testing.T, dsn string, connections int) *storage {
	t.Helper()
	db, err := NewEngine(&store.Opts{
		Driver: "sqlite3",
		Config: dsn,
		XORM:   store.XORM{MaxOpenConns: connections, MaxIdleConns: connections},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	s, ok := db.(*storage)
	require.True(t, ok, "expected SQLite storage, got %T", db)
	return s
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
		engine:     engine,
		readEngine: engine,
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
