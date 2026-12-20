// Copyright 2018 Drone.IO Inc.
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

//go:build cgo && sqlite

package datastore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"

	// Blank imports to register the sql drivers.
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"github.com/mattn/go-sqlite3"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
)

// Supported database drivers.
const (
	DriverSqlite   = "sqlite3"
	DriverMysql    = "mysql"
	DriverPostgres = "postgres"
)

func SupportedDriver(driver string) bool {
	switch driver {
	case DriverMysql, DriverPostgres, DriverSqlite:
		return true
	default:
		return false
	}
}

type sqliteFileConnector struct {
	dsn    string
	driver *sqlite3.SQLiteDriver
}

func (c sqliteFileConnector) Connect(context.Context) (driver.Conn, error) {
	return c.driver.Open(c.dsn)
}

func (c sqliteFileConnector) Driver() driver.Driver {
	return c.driver
}

func newSQLiteFileEngine(dsn, tempStore string) (*xorm.Engine, error) {
	tempStore = strings.ToUpper(tempStore)
	switch tempStore {
	case "DEFAULT", "FILE", "MEMORY", "0", "1", "2":
	default:
		return xorm.NewEngine(DriverSqlite, dsn)
	}

	// go-sqlite3 does not apply _temp_store itself. A connection hook also
	// configures new connections opened after the initial ping.
	pragma := "PRAGMA temp_store = " + tempStore
	db := sql.OpenDB(sqliteFileConnector{
		dsn: dsn,
		driver: &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			_, err := conn.Exec(pragma, nil)
			return err
		}},
	})
	engine, err := xorm.NewEngineWithDB(DriverSqlite, dsn, core.FromDB(db))
	if err != nil {
		_ = db.Close()
	}
	return engine, err
}
