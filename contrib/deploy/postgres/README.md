# PostgreSQL 17 on local NVMe

PostgreSQL uses the [PostgreSQL License](https://opensource.org/license/postgresql), which is OSI-approved. This opt-in deployment runs PostgreSQL as a separate service; it adds no Go dependencies to Cheetah.

## Start PostgreSQL

1. Verify the NVMe filesystem is mounted (`findmnt -T /mnt/nvme`) before creating the data directory. Default: `/mnt/nvme/cheetah/postgres`; set `CHEETAH_POSTGRES_DATA_DIR` to override it. Create the directory on that filesystem and ensure Docker can write to it. Do not share the directory with another PostgreSQL instance.
2. In this directory, set `CHEETAH_POSTGRES_ADMIN_PASSWORD` in the environment or in a mode-`0600` Compose `.env` file. Use a strong password and do not commit it. Run `docker compose up -d --wait`. The image creates the `cheetah` database on first initialization; changing initialization variables later does not change the existing database or password.
3. Create the application role in the fresh cluster. On the host, run `docker compose exec postgres psql -v ON_ERROR_STOP=1 -U postgres -d cheetah`, then enter:

   ```sql
   CREATE ROLE cheetah LOGIN;
   \password cheetah
   ALTER DATABASE cheetah OWNER TO cheetah;
   ```

   Use a separate strong password for the application role. It owns the database for schema upgrades but is not a superuser.

## Connect Cheetah

For a Cheetah server running on the same host, set the following service environment (use the real, URL-encoded password in the URI):

```dotenv
CHEETAH_DATABASE_DRIVER=postgres
CHEETAH_DATABASE_DATASOURCE=postgres://cheetah:PASSWORD@127.0.0.1:5432/cheetah?sslmode=disable
CHEETAH_DATABASE_MAX_CONNECTIONS=64
CHEETAH_DATABASE_IDLE_CONNECTIONS=16
CHEETAH_DATABASE_CONNECTION_TIMEOUT=5m
```

For a containerized Cheetah server, attach it to the same private Compose network and replace `127.0.0.1` in the URI with `postgres`. If you add that server to this Compose project, wait for the `postgres` service to be healthy before startup. Loopback binding restricts the published host port, not access from other containers on the private network. Use `sslmode=disable` only on loopback or a trusted same-host network; for remote access, require TLS with certificate verification and restrict the network. Prefer a secret file containing the entire URI over storing the password in a service environment.

| Flag                          | Environment variable                                                                                                      | Legacy alias                             |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------- |
| `--db-driver`                 | `CHEETAH_DATABASE_DRIVER`                                                                                                 | `WOODPECKER_DATABASE_DRIVER`             |
| `--db-datasource`             | `CHEETAH_DATABASE_DATASOURCE` (or set `CHEETAH_DATABASE_DATASOURCE_FILE` to the path of a file containing the datasource) | `WOODPECKER_DATABASE_DATASOURCE`         |
| `--db-max-open-connections`   | `CHEETAH_DATABASE_MAX_CONNECTIONS`                                                                                        | `WOODPECKER_DATABASE_MAX_CONNECTIONS`    |
| `--db-max-idle-connections`   | `CHEETAH_DATABASE_IDLE_CONNECTIONS`                                                                                       | `WOODPECKER_DATABASE_IDLE_CONNECTIONS`   |
| `--db-max-connection-timeout` | `CHEETAH_DATABASE_CONNECTION_TIMEOUT`                                                                                     | `WOODPECKER_DATABASE_CONNECTION_TIMEOUT` |

When set and readable, the datasource file takes precedence over the datasource environment variables. The connection timeout flag sets the connection **lifetime**, not a query or dial timeout. The sample limit of 64 is for one server against `max_connections = 100`; budget all server pools together and reserve slots for maintenance and administration. Adjust memory for the RAM available to PostgreSQL, not the whole host: `work_mem` can be consumed multiple times per query. Monitor checkpoint frequency, WAL space and vacuum progress on `pipelines`, `steps` and `log_entries`. Keep `synchronous_commit = on` for production by default. Setting it to `off` can improve write throughput but can lose recently acknowledged pipeline, step and log updates after a crash; record that setting in any performance comparison.

## Migrate from SQLite

1. Rehearse on a protected backup first, using the same Cheetah version for both databases. Apply outstanding SQLite schema migrations before the cutover. Block incoming triggers, webhooks and other writers, drain running and queued work, and stop all Cheetah servers. Save the original settings and protect the backup like production credentials. Make a consistent backup and check it rather than copying only the SQLite file when WAL might be present:

   ```sh
   umask 077
   sqlite3 "$SQLITE_DB" '.backup cheetah-pre-postgres.sqlite'
   sqlite3 cheetah-pre-postgres.sqlite 'PRAGMA integrity_check;'
   ```

   Set `SQLITE_DB` to the existing datasource path and require `ok` before proceeding. Keep the original database and backup untouched during the import.

2. Start the same Cheetah release once against the fresh PostgreSQL database, with ingress and agents still blocked. Wait for successful startup/schema creation, then stop it. Keep the PostgreSQL migration history, indexes and constraints. Clear any startup-generated application rows **only in this fresh target** (especially `server_configs`, whose source rows must be transferred to preserve server keys/settings). In `psql` connected to the fresh target as its owner:

   ```sql
   SELECT 'TRUNCATE TABLE ' || string_agg(format('%I.%I', schemaname, tablename), ', ')
   FROM pg_tables
   WHERE schemaname = 'public' AND tablename NOT IN ('migration', 'migrations')
   \gexec
   ```

3. Copy data, not SQLite DDL, with [pgloader](https://pgloader.readthedocs.io/en/latest/ref/sqlite.html). Save the following as a mode-`0600` `migrate.load` with the absolute backup path and the real datasource. Run `pgloader --on-error-stop migrate.load`. Use a pgloader build that supports the target's authentication; do not weaken PostgreSQL authentication to make an old client work.

   ```text
   LOAD DATABASE
        FROM sqlite:///absolute/path/cheetah-pre-postgres.sqlite
        INTO postgresql://cheetah:PASSWORD@127.0.0.1:5432/cheetah?sslmode=disable
        WITH data only, include no drop, create no indexes, no truncate, reset sequences
        EXCLUDING TABLE NAMES LIKE 'migration', 'migrations', 'sqlite_%';
   ```

   Require zero rejected rows. Rehearse type mapping (especially SQLite booleans, JSON and binary log/config data) and add explicit casts if the source needs them. Verify that each imported serial/identity sequence will issue an ID above the imported maximum. If the copy or validation fails, reinitialize the disposable target before retrying; do not append to a partial import. Protect and remove the loader file and any rejected-row artifacts after use.

4. Compare exact per-table row counts on both databases (excluding migration and SQLite internals). Spot-check pipeline history, step status, log contents and access to existing secrets without printing them. Restart Cheetah on PostgreSQL and run a test pipeline through an agent; verify that it completes, stores new records and can retrieve its logs. Reopen traffic only after checks pass. Set up and test PostgreSQL backups separately.
5. **Rollback:** block traffic and stop Cheetah again. Set `CHEETAH_DATABASE_DRIVER=sqlite3` and restore the original SQLite datasource (including clearing/replacing the Postgres datasource file and any flag overrides). Restart against the untouched SQLite database, or restore the backup if needed. PostgreSQL writes after cutover are not in SQLite: preserve the PostgreSQL database and reconcile those writes before reopening traffic if they matter.
