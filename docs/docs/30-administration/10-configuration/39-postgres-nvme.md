# PostgreSQL on local NVMe

PostgreSQL lets a busy Cheetah server handle concurrent pipeline, step and log writes without SQLite's single-writer limit. It runs as a separate service under the [OSI-approved PostgreSQL License](https://opensource.org/license/postgresql); Cheetah does not start or configure it.

## Configure the server host

Use the [PostgreSQL 17 deployment example](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/postgres) to put the data directory on a mounted local NVMe filesystem. The example publishes port `5432` only on host loopback. Set `CHEETAH_DATABASE_DRIVER=postgres` and pass the connection URI with `CHEETAH_DATABASE_DATASOURCE` or a secret file via `CHEETAH_DATABASE_DATASOURCE_FILE`. A Cheetah container on the same private Compose network uses `postgres` as the database hostname, not `127.0.0.1`.

Start with `CHEETAH_DATABASE_MAX_CONNECTIONS=64` for one Cheetah server and `max_connections = 100` in PostgreSQL. Leave room for administrative connections and budget memory for concurrent queries before raising either limit. The example tunes checkpoints, I/O and autovacuum for write-heavy CI and keeps synchronous commits enabled. Turning them off can lose recently acknowledged updates on a crash.

## Move an existing SQLite database

Follow the [migration and rollback guide](https://github.com/wsoltysiak-byte/Cheetah/tree/main/contrib/deploy/postgres#migrate-from-sqlite): drain CI and stop the server, back up SQLite, initialize the PostgreSQL schema, copy and verify the data and sequences, then smoke-test a pipeline before reopening traffic. Keep the SQLite backup for rollback; new PostgreSQL writes are not mirrored back to SQLite. See [server database configuration](./10-server.md#databases) for supported drivers and general guidance.
