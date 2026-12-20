---
toc_max_heading_level: 3
---

# Server

Cheetah reads `CHEETAH_*` environment variables. When a `CHEETAH_*` variable is unset, the matching `WOODPECKER_*` variable is still accepted. Pipeline files are loaded from `.cheetah.yml`, `.cheetah.yaml`, or `.cheetah/` first. `.woodpecker.yml`, `.woodpecker.yaml`, and `.woodpecker/` are still accepted when no Cheetah configuration is found.

## Forge and User configuration

Cheetah does not have its own user registration. Users are provided by your [forge](./12-forges/11-overview.md) (using OAuth2). The registration is closed by default (`CHEETAH_OPEN=false`). If the registration is open, any user with an account can log in to Cheetah with the configured forge.

You can also restrict the registration:

- closed registration and manually managing users with the CLI `cheetah-cli user`
- open registration and allowing certain admin users with the setting `CHEETAH_ADMIN`

  ```ini
  CHEETAH_OPEN=false
  CHEETAH_ADMIN=john.smith,jane_doe
  ```

- open registration and filtering by organizational affiliation with the setting `CHEETAH_ORGS`. For GitLab forges group names have to exact match, so members of group `group` are not permitted access if you set `CHEETAH_ORGS=group/subgroup`.

  ```ini
  CHEETAH_OPEN=true
  CHEETAH_ORGS=dolores,dog-patch
  ```

Administrators should also be explicitly set in your configuration.

```ini
CHEETAH_ADMIN=john.smith,jane_doe
```

## Repository configuration

Cheetah works with the user's OAuth permissions on the forge. By default Cheetah will synchronize all repositories the user has access to. Use the variable `CHEETAH_REPO_OWNERS` to filter which repos should only be synchronized by GitHub users. Normally you should enter the GitHub name of your company here.

```ini
CHEETAH_REPO_OWNERS=my_company,my_company_oss_github_user
```

## Databases

The default database engine of Cheetah is an embedded SQLite database which requires zero installation or configuration. But you can replace it with a MySQL/MariaDB or PostgreSQL database. There are also some fundamentals to keep in mind:

- Cheetah does not create your database automatically. If you are using the MySQL or Postgres driver you will need to manually create your database using `CREATE DATABASE`.

- Cheetah does not perform data archival; it considered out-of-scope for the project. Cheetah is rather conservative with the amount of data it stores, however, you should expect the database logs to grow the size of your database considerably.

- Cheetah automatically handles database migration, including the initial creation of tables and indexes. New versions of Cheetah will automatically upgrade the database unless otherwise specified in the release notes.

- Cheetah does not perform database backups. This should be handled by separate third party tools provided by your database vendor of choice.

On an M4 Pro with 32 GB of unified memory, `--profile mac-m4-pro-32gb` or `CHEETAH_PROFILE=mac-m4-pro-32gb` (`WOODPECKER_PROFILE` is also accepted) reduces the default maximum number of open database connections to four. Set `--db-max-open-connections` or `CHEETAH_DATABASE_MAX_CONNECTIONS` explicitly to override it. The profile does not change the database driver or the idle connection setting.

### SQLite

By default Cheetah uses a SQLite database stored under `/var/lib/cheetah/`. If using containers, you can mount a [data volume](https://docs.docker.com/storage/volumes/#create-and-manage-volumes) to persist the SQLite database.

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
+    volumes:
+      - cheetah-server-data:/var/lib/cheetah/
```

### MySQL/MariaDB

The below example demonstrates MySQL database configuration. See the official driver [documentation](https://github.com/go-sql-driver/mysql#dsn-data-source-name) for configuration options and examples.
The minimum version of MySQL/MariaDB required is determined by the `go-sql-driver/mysql` - see [it's README](https://github.com/go-sql-driver/mysql#requirements) for more information.

```ini
CHEETAH_DATABASE_DRIVER=mysql
CHEETAH_DATABASE_DATASOURCE=root:password@tcp(1.2.3.4:3306)/cheetah?parseTime=true
```

### PostgreSQL

The below example demonstrates Postgres database configuration. See the official driver [documentation](https://www.postgresql.org/docs/current/static/libpq-connect.html#LIBPQ-CONNSTRING) for configuration options and examples.
Please use Postgres versions equal or higher than **11**.

```ini
CHEETAH_DATABASE_DRIVER=postgres
CHEETAH_DATABASE_DATASOURCE=postgres://root:password@1.2.3.4:5432/postgres?sslmode=disable
```

For a write-heavy CI server, see [PostgreSQL on local NVMe](./39-postgres-nvme.md) for a tuned deployment and a SQLite migration guide.

## TLS

Cheetah supports SSL configuration by mounting certificates into your container.

```ini
CHEETAH_SERVER_CERT=/etc/certs/cheetah.example.com/server.crt
CHEETAH_SERVER_KEY=/etc/certs/cheetah.example.com/server.key
```

TLS support is provided using the [ListenAndServeTLS](https://golang.org/pkg/net/http/#ListenAndServeTLS) function from the Go standard library.

### Container configuration

In addition to the ports shown in the [docker-compose](../05-installation/10-docker-compose.md) installation, port `443` must be exposed:

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     ports:
+      - 80:80
+      - 443:443
       - 9000:9000
```

Additionally, the certificate and key must be mounted and referenced:

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     environment:
+      - CHEETAH_SERVER_CERT=/etc/certs/cheetah.example.com/server.crt
+      - CHEETAH_SERVER_KEY=/etc/certs/cheetah.example.com/server.key
     volumes:
+      - /etc/certs/cheetah.example.com/server.crt:/etc/certs/cheetah.example.com/server.crt
+      - /etc/certs/cheetah.example.com/server.key:/etc/certs/cheetah.example.com/server.key
```

## Reverse Proxy

### Apache

This guide provides a brief overview for installing Cheetah server behind the Apache2 web-server. This is an example configuration:

<!-- cspell:ignore apacheconf -->

```apacheconf
ProxyPreserveHost On

RequestHeader set X-Forwarded-Proto "https"

ProxyPass / http://127.0.0.1:8000/
ProxyPassReverse / http://127.0.0.1:8000/
```

You must have these Apache modules installed:

- `proxy`
- `proxy_http`

You must configure Apache to set `X-Forwarded-Proto` when using https.

```diff
 ProxyPreserveHost On

+RequestHeader set X-Forwarded-Proto "https"

 ProxyPass / http://127.0.0.1:8000/
 ProxyPassReverse / http://127.0.0.1:8000/
```

### Nginx

This guide provides a basic overview for installing Cheetah server behind the Nginx web-server. For more advanced configuration options please consult the official Nginx [documentation](https://docs.nginx.com/nginx/admin-guide).

Example configuration:

```nginx
server {
    listen 80;
    server_name cheetah.example.com;

    location / {
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Host $http_host;

        proxy_pass http://127.0.0.1:8000;
        proxy_redirect off;
        proxy_http_version 1.1;
        proxy_buffering off;

        chunked_transfer_encoding off;
    }
}
```

You must configure the proxy to set `X-Forwarded` proxy headers:

```diff
 server {
     listen 80;
     server_name cheetah.example.com;

     location / {
+        proxy_set_header X-Forwarded-For $remote_addr;
+        proxy_set_header X-Forwarded-Proto $scheme;

         proxy_pass http://127.0.0.1:8000;
         proxy_redirect off;
         proxy_http_version 1.1;
         proxy_buffering off;

         chunked_transfer_encoding off;
     }
 }
```

### Caddy

This guide provides a brief overview for installing Cheetah server behind the [Caddy web-server](https://caddyserver.com/). This is an example caddyfile proxy configuration:

```caddy
# expose WebUI and API
cheetah.example.com {
  reverse_proxy cheetah-server:8000
}

# expose gRPC
cheetah-agent.example.com {
  reverse_proxy h2c://cheetah-server:9000
}
```

### Tunnelmole

[Tunnelmole](https://github.com/robbie-cahill/tunnelmole-client) is an open source tunneling tool.

Start by [installing tunnelmole](https://github.com/robbie-cahill/tunnelmole-client#installation).

After the installation, run the following command to start tunnelmole:

```bash
tmole 8000
```

It will start a tunnel and will give a response like this:

```bash
➜  ~ tmole 8000
http://bvdo5f-ip-49-183-170-144.tunnelmole.net is forwarding to localhost:8000
https://bvdo5f-ip-49-183-170-144.tunnelmole.net is forwarding to localhost:8000
```

Set `CHEETAH_HOST` to the Tunnelmole URL (`xxx.tunnelmole.net`) and start the server.

### Ngrok

[Ngrok](https://ngrok.com/) is a popular closed source tunnelling tool. After installing ngrok, open a new console and run the following command:

```bash
ngrok http 8000
```

Set `CHEETAH_HOST` to the ngrok URL (usually xxx.ngrok.io) and start the server.

### Traefik

To install the Cheetah server behind a [Traefik](https://traefik.io/) load balancer, you must expose both the `http` and the `gRPC` ports. Here is a comprehensive example, considering you are running Traefik with docker swarm and want to do TLS termination and automatic redirection from http to https.

<!-- cspell:words redirectscheme certresolver  -->

```yaml
services:
  server:
    image: ghcr.io/wsoltysiak-byte/cheetah-server:latest
    environment:
      - CHEETAH_OPEN=true
      - CHEETAH_ADMIN=your_admin_user
      # other settings ...

    networks:
      - dmz # externally defined network, so that traefik can connect to the server
    volumes:
      - cheetah-server-data:/var/lib/cheetah/

    deploy:
      labels:
        - traefik.enable=true

        # web server
        - traefik.http.services.cheetah-service.loadbalancer.server.port=8000

        - traefik.http.routers.cheetah-secure.rule=Host(`ci.example.com`)
        - traefik.http.routers.cheetah-secure.tls=true
        - traefik.http.routers.cheetah-secure.tls.certresolver=letsencrypt
        - traefik.http.routers.cheetah-secure.entrypoints=web-secure
        - traefik.http.routers.cheetah-secure.service=cheetah-service

        - traefik.http.routers.cheetah.rule=Host(`ci.example.com`)
        - traefik.http.routers.cheetah.entrypoints=web
        - traefik.http.routers.cheetah.service=cheetah-service

        - traefik.http.middlewares.cheetah-redirect.redirectscheme.scheme=https
        - traefik.http.middlewares.cheetah-redirect.redirectscheme.permanent=true
        - traefik.http.routers.cheetah.middlewares=cheetah-redirect@docker

        #  gRPC service
        - traefik.http.services.cheetah-grpc.loadbalancer.server.port=9000
        - traefik.http.services.cheetah-grpc.loadbalancer.server.scheme=h2c

        - traefik.http.routers.cheetah-grpc-secure.rule=Host(`cheetah-grpc.example.com`)
        - traefik.http.routers.cheetah-grpc-secure.tls=true
        - traefik.http.routers.cheetah-grpc-secure.tls.certresolver=letsencrypt
        - traefik.http.routers.cheetah-grpc-secure.entrypoints=web-secure
        - traefik.http.routers.cheetah-grpc-secure.service=cheetah-grpc

        - traefik.http.routers.cheetah-grpc.rule=Host(`cheetah-grpc.example.com`)
        - traefik.http.routers.cheetah-grpc.entrypoints=web
        - traefik.http.routers.cheetah-grpc.service=cheetah-grpc

        - traefik.http.middlewares.cheetah-grpc-redirect.redirectscheme.scheme=https
        - traefik.http.middlewares.cheetah-grpc-redirect.redirectscheme.permanent=true
        - traefik.http.routers.cheetah-grpc.middlewares=cheetah-grpc-redirect@docker

volumes:
  cheetah-server-data:
    driver: local

networks:
  dmz:
    external: true
```

## Metrics

### Endpoint

Cheetah is compatible with Prometheus and exposes a `/metrics` endpoint if the environment variable `CHEETAH_PROMETHEUS_AUTH_TOKEN` is set. Please note that access to the metrics endpoint is restricted and requires the authorization token from the environment variable mentioned above.

```yaml
global:
  scrape_interval: 60s

scrape_configs:
  - job_name: 'cheetah'
    bearer_token: dummyToken...

    static_configs:
      - targets: ['cheetah.domain.com']
```

### Authorization

An administrator will need to generate a user API token and configure in the Prometheus configuration file as a bearer token. Please see the following example:

```diff
 global:
   scrape_interval: 60s

 scrape_configs:
   - job_name: 'cheetah'
+    bearer_token: dummyToken...

     static_configs:
        - targets: ['cheetah.domain.com']
```

As an alternative, the token can also be read from a file:

```diff
 global:
   scrape_interval: 60s

 scrape_configs:
   - job_name: 'cheetah'
+    bearer_token_file: /etc/secrets/cheetah-monitoring-token

     static_configs:
        - targets: ['cheetah.domain.com']
```

### Reference

List of Prometheus metrics specific to Cheetah:

```yaml
# HELP cheetah_pipeline_count Pipeline count.
# TYPE cheetah_pipeline_count counter
cheetah_pipeline_count{branch="main",pipeline="total",repo="cheetah-ci/cheetah",status="success"} 3
cheetah_pipeline_count{branch="dev",pipeline="total",repo="cheetah-ci/cheetah",status="success"} 3
# HELP cheetah_pipeline_time Build time.
# TYPE cheetah_pipeline_time gauge
cheetah_pipeline_time{branch="main",pipeline="total",repo="cheetah-ci/cheetah",status="success"} 116
cheetah_pipeline_time{branch="dev",pipeline="total",repo="cheetah-ci/cheetah",status="success"} 155
# HELP cheetah_pipeline_total_count Total number of builds.
# TYPE cheetah_pipeline_total_count gauge
cheetah_pipeline_total_count 1025
# HELP cheetah_pending_steps Total number of pending pipeline steps.
# TYPE cheetah_pending_steps gauge
cheetah_pending_steps 0
# HELP cheetah_repo_count Total number of repos.
# TYPE cheetah_repo_count gauge
cheetah_repo_count 9
# HELP cheetah_running_steps Total number of running pipeline steps.
# TYPE cheetah_running_steps gauge
cheetah_running_steps 0
# HELP cheetah_user_count Total number of users.
# TYPE cheetah_user_count gauge
cheetah_user_count 1
# HELP cheetah_waiting_steps Total number of pipeline waiting on deps.
# TYPE cheetah_waiting_steps gauge
cheetah_waiting_steps 0
# HELP cheetah_worker_count Total number of workers.
# TYPE cheetah_worker_count gauge
cheetah_worker_count 4
# HELP cheetah_step_failures_total Total number of pipeline step failures.
# TYPE cheetah_step_failures_total counter
cheetah_step_failures_total{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah"} 1
# HELP cheetah_step_duration_seconds Step duration in seconds.
# TYPE cheetah_step_duration_seconds histogram
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="1"} 0
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="5"} 0
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="10"} 0
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="30"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="60"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="300"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="600"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="1800"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="3600"} 1
cheetah_step_duration_seconds_bucket{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah",le="+Inf"} 1
cheetah_step_duration_seconds_sum{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah"} 12
cheetah_step_duration_seconds_count{repo="cheetah-ci/cheetah",step="deploy",workflow="cheetah"} 1
```

Step-level metrics are exported as long as `CHEETAH_STEP_LEVEL_METRICS` is not disabled.

#### Example response structure

```json
{
  "configs": [
    {
      "name": "central-override",
      "data": "steps:\n  - name: backend\n    image: alpine\n    commands:\n      - echo \"Hello there from ConfigAPI\"\n"
    }
  ]
}
```

## UI customization

Cheetah supports custom JS and CSS files. These files must be present in the server's filesystem.
They can be backed in a Docker image or mounted from a ConfigMap inside a Kubernetes environment.
The configuration variables are independent of each other, which means it can be just one file present, or both.

```ini
CHEETAH_CUSTOM_CSS_FILE=/usr/local/www/cheetah.css
CHEETAH_CUSTOM_JS_FILE=/usr/local/www/cheetah.js
```

The examples below show how to place a banner message in the top navigation bar of Cheetah.

```css title="cheetah.css"
.banner-message {
  position: absolute;
  width: 280px;
  height: 40px;
  margin-left: 240px;
  margin-top: 5px;
  padding-top: 5px;
  font-weight: bold;
  background: red no-repeat;
  text-align: center;
}
```

```javascript title="cheetah.js"
// place/copy a minified version of your preferred lightweight JavaScript library here ...
!(function () {
  'use strict';
  function e() {} /*...*/
})();

$().ready(function () {
  $('.app nav img').first().htmlAfter("<div class='banner-message'>This is a demo banner message :)</div>");
});
```

## Environment variables

### LOG_LEVEL

- Name: `CHEETAH_LOG_LEVEL`
- Default: `info`

Configures the logging level. Possible values are `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic`, `disabled` and empty.

---

### LOG_FILE

- Name: `CHEETAH_LOG_FILE`
- Default: `stderr`

Output destination for logs.
'stdout' and 'stderr' can be used as special keywords.

---

### TRACE_PIPELINE_TIMING

- Name: `CHEETAH_TRACE_PIPELINE_TIMING`
- Default: `false`

Writes pipeline lifecycle timings (webhook received, pipeline inserted, config fetched, enqueue, `Next`, `Done`, run finished, log delivery) to stderr as one JSON object per line, independent of the log level. Timestamps are monotonic nanoseconds since process start and can only be compared within one process. The `bench/` harness reads these lines with `-trace-log`.

---

### DATABASE_LOG

- Name: `CHEETAH_DATABASE_LOG`
- Default: `false`

Enable logging in database engine (currently xorm).

---

### DATABASE_LOG_SQL

- Name: `CHEETAH_DATABASE_LOG_SQL`
- Default: `false`

Enable logging of sql commands.

---

### DATABASE_MAX_CONNECTIONS

- Name: `CHEETAH_DATABASE_MAX_CONNECTIONS`
- Default: `100`

Max database connections xorm is allowed create.

---

### DATABASE_IDLE_CONNECTIONS

- Name: `CHEETAH_DATABASE_IDLE_CONNECTIONS`
- Default: `2`

Amount of database connections xorm will hold open.

---

### DATABASE_CONNECTION_TIMEOUT

- Name: `CHEETAH_DATABASE_CONNECTION_TIMEOUT`
- Default: `3 Seconds`

Time an active database connection is allowed to stay open.

---

### DATABASE_MAX_RETRIES

- Name: `CHEETAH_DATABASE_MAX_RETRIES`
- Default: `10`

Maximum number of retries for the initial connection to the database.

---

### DEBUG_PRETTY

- Name: `CHEETAH_DEBUG_PRETTY`
- Default: `false`

Enable pretty-printed debug output.

---

### DEBUG_NOCOLOR

- Name: `CHEETAH_DEBUG_NOCOLOR`
- Default: `true`

Disable colored debug output.

---

### HOST

- Name: `CHEETAH_HOST`
- Default: none

Server fully qualified URL of the user-facing hostname, port (if not default for HTTP/HTTPS) and path prefix.

Examples:

- `CHEETAH_HOST=http://cheetah.example.org`
- `CHEETAH_HOST=http://example.org/cheetah`
- `CHEETAH_HOST=http://example.org:1234/cheetah`

---

### SERVER_ADDR

- Name: `CHEETAH_SERVER_ADDR`
- Default: `:8000`

Configures the HTTP listener, supports unix socket via unix:// prefix".

---

### UNIX_SOCKET_PERMISSION

- Name: `CHEETAH_UNIX_SOCKET_PERMISSION`
- Default: none

File mode for the HTTP unix socket when `CHEETAH_SERVER_ADDR` uses the `unix://` prefix, for example `660` or `666`.

---

### SERVER_ADDR_TLS

- Name: `CHEETAH_SERVER_ADDR_TLS`
- Default: `:443`

Configures the HTTPS listener port when SSL is enabled.

---

### SERVER_CERT

- Name: `CHEETAH_SERVER_CERT`
- Default: none

Path to an SSL certificate used by the server to accept HTTPS requests.

Example: `CHEETAH_SERVER_CERT=/path/to/cert.pem`

---

### SERVER_KEY

- Name: `CHEETAH_SERVER_KEY`
- Default: none

Path to an SSL certificate key used by the server to accept HTTPS requests.

Example: `CHEETAH_SERVER_KEY=/path/to/key.pem`

---

### CUSTOM_CSS_FILE

- Name: `CHEETAH_CUSTOM_CSS_FILE`
- Default: none

File path for the server to serve a custom .CSS file, used for customizing the UI.
Can be used for showing banner messages, logos, or environment-specific hints (a.k.a. white-labeling).
The file must be UTF-8 encoded, to ensure all special characters are preserved.

Example: `CHEETAH_CUSTOM_CSS_FILE=/usr/local/www/cheetah.css`

---

### CUSTOM_JS_FILE

- Name: `CHEETAH_CUSTOM_JS_FILE`
- Default: none

File path for the server to serve a custom .JS file, used for customizing the UI.
Can be used for showing banner messages, logos, or environment-specific hints (a.k.a. white-labeling).
The file must be UTF-8 encoded, to ensure all special characters are preserved.

Example: `CHEETAH_CUSTOM_JS_FILE=/usr/local/www/cheetah.js`

---

### GRPC_ADDR

- Name: `CHEETAH_GRPC_ADDR`
- Default: `:9000`

Configures the gRPC listener. Use `localhost:9000` or any IP address to bind it to a specific interface.
If you want an unix socket use `unix://` prefix, for example `unix:///run/cheetah-grcp.sock`.

---

### GRPC_SECRET

- Name: `CHEETAH_GRPC_SECRET`
- Default: none

Configures the secret used to sign JWTs for gRPC connections.

If this setting is empty, the server generates a secure temporary secret and logs a warning. The generated secret is not persisted and changes each time the server starts. Configure and persist a secret to keep it stable across restarts. Setting this explicitly is important for high availability (HA) setups with multiple server replicas: each replica would otherwise generate its own secret and reject the gRPC tokens issued by the other replicas. Generate a secure secret with:

```shell
openssl rand -hex 32
```

Store the generated value securely and provide it through `CHEETAH_GRPC_SECRET` or `CHEETAH_GRPC_SECRET_FILE`.

After this secret is rotated, connected agents reauthenticate when the server rejects their old token. Agents do not need to be restarted as long as `CHEETAH_AGENT_SECRET` remains unchanged.

---

### GRPC_SECRET_FILE

- Name: `CHEETAH_GRPC_SECRET_FILE`
- Default: none

Read the value for `CHEETAH_GRPC_SECRET` from the specified filepath. The file should be stored persistently and only be readable by the Cheetah server.

---

### METRICS_SERVER_ADDR

- Name: `CHEETAH_METRICS_SERVER_ADDR`
- Default: none

Configures an unprotected metrics endpoint. An empty value disables the metrics endpoint completely.

Example: `:9001`

---

### STEP_LEVEL_METRICS

- Name: `CHEETAH_STEP_LEVEL_METRICS`
- Default: `true`

Enable step-level metrics, including failed step counters and step duration histograms.

---

### ADMIN

- Name: `CHEETAH_ADMIN`
- Default: none

Comma-separated list of users who become server admins when they sign in.
The list is read at server start.
With [multiple forges](./12-forges/11-overview.md#granting-admin), a user with a listed login on any connected forge becomes admin, unless you explicitly set `CHEETAH_ADMIN_PRIMARY_FORGE_ONLY=false`.

Example: `CHEETAH_ADMIN=user1,user2`

:::warning
The list only grants admin access, it never revokes it.
To revoke a listed user, revoke admin access in the admin settings or with the users API and also remove them from the list.
Otherwise they are admin again at their first sign in after the next server restart.
:::

### ADMIN_PRIMARY_FORGE_ONLY

- Name: `CHEETAH_ADMIN_PRIMARY_FORGE_ONLY`
- Default: false

Only ever grant admin access to users of the primary forge (the one configured via environment variables).

---

### ORGS

- Name: `CHEETAH_ORGS`
- Default: none

Comma-separated list of approved organizations. For GitLab forges this is the `full_path` [attribute](https://docs.gitlab.com/api/groups/).

Example: `org1,org2`

This setting applies to all [forges](./12-forges/11-overview.md). A forge can allow further organizations in addition, configured in the admin UI (`Settings` -> `Forges` -> `Advanced options`). As organization names are only unique within a single forge, someone could create an organization with a name from this setting on another connected forge to gain access.
If you connected more than one forge, you should therefore leave this setting empty and configure the allowed organizations per forge. See [restricting who can log in](./12-forges/11-overview.md#restricting-who-can-log-in) for details.

---

### REPO_OWNERS

- Name: `CHEETAH_REPO_OWNERS`
- Default: none

Repositories by those owners will be allowed to be used in cheetah.

Example: `user1,user2`

---

### OPEN

- Name: `CHEETAH_OPEN`
- Default: `false`

Enable to allow user registration.

---

### AUTHENTICATE_PUBLIC_REPOS

- Name: `CHEETAH_AUTHENTICATE_PUBLIC_REPOS`
- Default: `false`

Always use authentication to clone repositories even if they are public. Needed if the forge requires to always authenticate as used by many companies.

---

### ASYNC_REPOSITORY_UPDATE

- Name: `CHEETAH_ASYNC_REPOSITORY_UPDATE`
- Default: `false`

Enable asynchronous fetching user permissions for repositories. Will drastically improve login speed for user login if the organisation has many git repositories.

When disabled (default) users will have to wait for all repository access information before being redirected to the Cheetah homepage. Choose this for strong consistency.

When enabled users will immediately be redirected to the Cheetah homepage, but might see outdated information if repository access changed or new repositories were added. Choose this for eventual consistency.

---

### DEFAULT_ALLOW_PULL_REQUESTS

- Name: `CHEETAH_DEFAULT_ALLOW_PULL_REQUESTS`
- Default: `true`

The default setting for allowing pull requests on a repo.

---

### DEFAULT_APPROVAL_MODE

- Name: `CHEETAH_DEFAULT_APPROVAL_MODE`
- Default: `forks`

The default setting for the approval mode on a repo. Possible values: `none`, `forks`, `pull_requests` or `all_events`.

Also see [security boundaries](../../20-usage/17-security-boundaries.md#approval-of-pipelines).

---

### DEFAULT_CANCEL_PREVIOUS_PIPELINE_EVENTS

- Name: `CHEETAH_DEFAULT_CANCEL_PREVIOUS_PIPELINE_EVENTS`
- Legacy fallback: `WOODPECKER_DEFAULT_CANCEL_PREVIOUS_PIPELINE_EVENTS` (used when the `CHEETAH_` variable is not set)
- Default: `push, pull_request`

Comma-separated list of events for which a newer pipeline cancels older pipelines. This sets `cancel_previous_pipeline_events` when a repository is activated for the first time. Change that repository setting to override the default, or set it to an empty list to disable automatic cancellation.

When a newer pipeline starts for a configured event, Cheetah cancels older pending, running, or blocked pipelines in the same repository for the same event. Pushes match by branch and leave other branches alone. Other events match by refspec; for a pull request, this is its source and target branch pair.

The older pipeline records the newer pipeline number in `cancel_info.superseded_by`. Pipelines that never started are marked `canceled`; pipelines that had started are marked `killed`.

---

### DEFAULT_CLONE_PLUGIN

- Name: `CHEETAH_DEFAULT_CLONE_PLUGIN`
- Default: `docker.io/woodpeckerci/plugin-git`

The default docker image to be used when cloning the repo.

It is also added to the trusted clone plugin list.

### DEFAULT_WORKFLOW_LABELS

- Name: `CHEETAH_DEFAULT_WORKFLOW_LABELS`
- Default: none

You can specify default label/platform conditions that will be used for agent selection for workflows that does not have labels conditions set.

Example: `platform=linux/amd64,backend=docker`

### DEFAULT_PIPELINE_TIMEOUT

- Name: `CHEETAH_DEFAULT_PIPELINE_TIMEOUT`
- Default: 60

The default time for a repo in minutes before a pipeline gets killed

### MAX_PIPELINE_TIMEOUT

- Name: `CHEETAH_MAX_PIPELINE_TIMEOUT`
- Default: 120

The maximum time in minutes you can set in the repo settings before a pipeline gets killed

---

### MAX_PIPELINE_LOG_LINE_COUNT

- Name: `CHEETAH_MAX_PIPELINE_LOG_LINE_COUNT`
- Default: `5000`

Maximum number of lines to show in a pipeline log. This also caps step log API requests that use `tail` or `limit`. An `offset` request without a `limit` uses this setting as its page size. Requests without pagination still return the full log.

---

### AGENT_TOKENS

- Name: `CHEETAH_AGENT_TOKENS`
- Default: `false`

Enables scoped agent tokens. Users manage them at `/api/user/agent-tokens`: `POST` with `{"name": "...", "repos": [repo IDs], "scopes": ["read", "trigger", "cancel"], "expires_at": <Unix seconds>}` returns the credential once, `GET` lists metadata, and `DELETE /api/user/agent-tokens/<id>` revokes a token. A scoped token can only read, trigger or restart, and cancel pipelines of its repos, and only while its owner keeps the needed repo permission. It cannot access secrets, settings, user, or admin endpoints. When disabled, these endpoints return `404` and scoped tokens are rejected; personal tokens work the same either way.

---

### AGENT_TOKEN_TRIGGER_RATE_LIMIT

- Name: `CHEETAH_AGENT_TOKEN_TRIGGER_RATE_LIMIT`
- Default: `30`

Pipeline trigger and restart requests allowed per scoped agent token each minute on each server. Excess requests return `429 Too Many Requests` with `Retry-After`. `0` disables the limit.

---

### WEBHOOK_SYNC_TIMEOUT

- Name: `CHEETAH_WEBHOOK_SYNC_TIMEOUT`
- Default: `5s`

Maximum time to wait for the pipeline creation triggered by an incoming webhook. After that, the server responds with `202 Accepted` and finishes it in the background. `0` disables the fallback and always responds synchronously.

---

### SESSION_EXPIRES

- Name: `CHEETAH_SESSION_EXPIRES`
- Default: `72h`

Configures the session expiration time.
Context: when someone does log into Cheetah, a temporary session token is created.
As long as the session is valid (until it expires or log-out),
a user can log into Cheetah, without re-authentication.

### PLUGINS_PRIVILEGED

- Name: `CHEETAH_PLUGINS_PRIVILEGED`
- Default: none

Docker images to run in privileged mode. Only change if you are sure what you do!

You should specify the tag of your images too, as this enforces exact matches.

Also see [security boundaries](../../20-usage/17-security-boundaries.md#plugins).

### PLUGINS_TRUSTED_CLONE

- Name: `CHEETAH_PLUGINS_TRUSTED_CLONE`
- Default: `docker.io/woodpeckerci/plugin-git,docker.io/woodpeckerci/plugin-git,quay.io/woodpeckerci/plugin-git`

Plugins which are trusted to handle the Git credential info in clone steps.
If a clone step use an image not in this list, Git credentials will not be injected and users have to use other methods (e.g. secrets) to clone non-public repos.

You should specify the tag of your images too, as this enforces exact matches.

Also see [security boundaries](../../20-usage/17-security-boundaries.md#git-credentials).

<!-- ---

### `VOLUME`

- Name: `CHEETAH_VOLUME`
- Default: none

Comma-separated list of Docker volumes that are mounted into every pipeline step.

Example: `CHEETAH_VOLUME=/path/on/host:/path/in/container:rw`| -->

---

### DOCKER_CONFIG

- Name: `CHEETAH_DOCKER_CONFIG`
- Default: none

Configures a specific private registry config for all pipelines.

Example: `CHEETAH_DOCKER_CONFIG=/home/user/.docker/config.json`

---

### ENVIRONMENT

- Name: `CHEETAH_ENVIRONMENT`
- Default: none

If you want specific environment variables to be available in all of your pipelines use the `CHEETAH_ENVIRONMENT` setting on the Cheetah server. Note that these can't overwrite any existing, built-in variables.

Example: `CHEETAH_ENVIRONMENT=first_var:value1,second_var:value2`

<!-- ---

### NETWORK

- Name: `CHEETAH_NETWORK`
- Default: none

Comma-separated list of Docker networks that are attached to every pipeline step.

Example: `CHEETAH_NETWORK=network1,network2` -->

---

### AGENT_SECRET

- Name: `CHEETAH_AGENT_SECRET`
- Default: none

A shared secret used by server and agents to authenticate communication. A secret can be generated by `openssl rand -hex 32`.

---

### AGENT_SECRET_FILE

- Name: `CHEETAH_AGENT_SECRET_FILE`
- Default: none

Read the value for `CHEETAH_AGENT_SECRET` from the specified filepath

---

### DISABLE_USER_AGENT_REGISTRATION

- Name: `CHEETAH_DISABLE_USER_AGENT_REGISTRATION`
- Default: false

By default, users can create new agents for their repos they have admin access to.
If an instance admin doesn't want this feature enabled, they can disable the API and hide the Web UI elements.

:::note
You should set this option if you have, for example,
global secrets and don't trust your users to create a rogue agent and pipeline for secret extraction.
:::

Also see [security boundaries](../../20-usage/17-security-boundaries.md#agents-and-backends).

---

### KEEPALIVE_MIN_TIME

- Name: `CHEETAH_KEEPALIVE_MIN_TIME`
- Default: none

Server-side enforcement policy on the minimum amount of time a client should wait before sending a keepalive ping.

Example: `CHEETAH_KEEPALIVE_MIN_TIME=10s`

---

### DATABASE_DRIVER

- Name: `CHEETAH_DATABASE_DRIVER`
- Default: `sqlite3`

The database driver name. Possible values are `sqlite3`, `mysql` or `postgres`.

---

### DATABASE_DATASOURCE

- Name: `CHEETAH_DATABASE_DATASOURCE`
- Default: `cheetah.sqlite` if not running inside a container, `/var/lib/cheetah/cheetah.sqlite` if running inside a container

The database connection string. The default value is the path of the embedded SQLite database file.

Example:

```bash
# MySQL
# https://github.com/go-sql-driver/mysql#dsn-data-source-name
CHEETAH_DATABASE_DATASOURCE=root:password@tcp(1.2.3.4:3306)/cheetah?parseTime=true

# PostgreSQL
# https://www.postgresql.org/docs/current/static/libpq-connect.html#LIBPQ-CONNSTRING
CHEETAH_DATABASE_DATASOURCE=postgres://root:password@1.2.3.4:5432/cheetah?sslmode=disable
```

---

### DATABASE_DATASOURCE_FILE

- Name: `CHEETAH_DATABASE_DATASOURCE_FILE`
- Default: none

Read the value for `CHEETAH_DATABASE_DATASOURCE` from the specified filepath

---

### PROMETHEUS_AUTH_TOKEN

- Name: `CHEETAH_PROMETHEUS_AUTH_TOKEN`
- Default: none

Token to secure the Prometheus metrics endpoint.
Must be set to enable the endpoint.

---

### PROMETHEUS_AUTH_TOKEN_FILE

- Name: `CHEETAH_PROMETHEUS_AUTH_TOKEN_FILE`
- Default: none

Read the value for `CHEETAH_PROMETHEUS_AUTH_TOKEN` from the specified filepath

---

### STATUS_CONTEXT

- Name: `CHEETAH_STATUS_CONTEXT`
- Default: `ci/cheetah`

Context prefix Cheetah will use to publish status messages to SCM. You probably will only need to change it if you run multiple Cheetah instances for a single repository.

---

### STATUS_CONTEXT_FORMAT

- Name: `CHEETAH_STATUS_CONTEXT_FORMAT`
- Default: `{{ .context }}/{{ .event }}/{{ .workflow }}{{if not (eq .axis_id 0)}}/{{.axis_id}}{{end}}`

Template for the status messages published to forges, uses [Go templates](https://pkg.go.dev/text/template) as template language.
Supported variables:

- `context`: Cheetah's context (see `CHEETAH_STATUS_CONTEXT`)
- `event`: the event which started the pipeline
- `workflow`: the workflow's name
- `owner`: the repo's owner
- `repo`: the repo's name

---

### CONFIG_EXTENSION_ENDPOINT

- Name: `CHEETAH_CONFIG_EXTENSION_ENDPOINT`
- Default: none

Specify a configuration extension endpoint, see [Configuration Extension](../../20-usage/72-extensions/40-configuration-extension.md)

---

### DEFAULT_PIPELINE_CONFIGS

- Name: `CHEETAH_DEFAULT_PIPELINE_CONFIGS`
- Default: `.cheetah/`, `.cheetah.yaml`, `.cheetah.yml`

Specify the default pipeline config paths.

---

### DEFAULT_PIPELINE_CONFIG_EXTENSIONS

- Name: `CHEETAH_DEFAULT_PIPELINE_CONFIG_EXTENSIONS`
- Default: `.yaml`, `.yml`

Specify the default pipeline config extensions when scanning a pipeline config directory.

---

### CONFIG_EXTENSION_EXCLUSIVE

- Name: `CHEETAH_CONFIG_EXTENSION_EXCLUSIVE`
- Default: false

Whether the forge request should be skipped for the global configuration endpoint.

:::warning
If you enable this, all repos will exclusively use the global config service endpoint. There is no possibility to directly define pipelines in the forge, except the extension handles this case itself as well.
:::

---

### CONFIG_EXTENSION_NETRC

- Name: `CHEETAH_CONFIG_EXTENSION_NETRC`
- Default: false

Send `netrc` to the config extension endpoint.

:::warning
The `netrc` data is pretty powerful as it contains credentials to access the repository. You can use this to clone the repository or even use the forge API to get more information about the repository.
:::

---

### SECRET_EXTENSION_ENDPOINT

- Name: `CHEETAH_SECRET_EXTENSION_ENDPOINT`
- Default: none

Specify a secret extension endpoint, see [Secret Extension](../../20-usage/72-extensions/55-secret-extension.md)

---

### SECRET_EXTENSION_NETRC

- Name: `CHEETAH_SECRET_EXTENSION_NETRC`
- Default: false

Send `netrc` to the secret extension endpoint.

:::warning
The `netrc` data is pretty powerful as it contains credentials to access the repository. You can use this to clone the repository or even use the forge API to get more information about the repository.
:::

---

### REGISTRY_EXTENSION_ENDPOINT

- Name: `CHEETAH_REGISTRY_EXTENSION_ENDPOINT`
- Default: none

Specify a registry extension endpoint, see [Registry Extension](../../20-usage/72-extensions/50-registry-extension.md)

---

### REGISTRY_EXTENSION_NETRC

- Name: `CHEETAH_REGISTRY_EXTENSION_NETRC`
- Default: false

Send `netrc` to the registry extension endpoint.

:::warning
The `netrc` data is pretty powerful as it contains credentials to access the repository. You can use this to clone the repository or even use the forge API to get more information about the repository.
:::

---

### EXTENSIONS_ALLOWED_HOSTS

- Name: `CHEETAH_EXTENSIONS_ALLOWED_HOSTS`
- Default: `external`

Comma-separated list of hosts that are allowed to be contacted by extensions. Possible values are `loopback`, `private`, `external`, `*` or CIDR list.

Also see [security boundaries](../../20-usage/17-security-boundaries.md#extensions).

---

### FORGE_TIMEOUT

- Name: `CHEETAH_FORGE_TIMEOUT`
- Default: 30s

Specify timeout when fetching the Cheetah configuration from forge. See <https://pkg.go.dev/time#ParseDuration> for syntax reference.

---

### FORGE_RETRY

- Name: `CHEETAH_FORGE_RETRY`
- Default: 3

Specify how many retries of fetching the Cheetah configuration from a forge are done before we fail.

---

### ENABLE_SWAGGER

- Name: `CHEETAH_ENABLE_SWAGGER`
- Default: true

Enable the Swagger UI for API documentation.

---

### DISABLE_VERSION_CHECK

- Name: `CHEETAH_DISABLE_VERSION_CHECK`
- Default: false

Disable version check in admin web UI.

---

### LOG_STORE

- Name: `CHEETAH_LOG_STORE`
- Default: `database`

Where to store logs. Possible values:

- `database`: stores the logs in the database
- `file`: stores logs in JSON files on the files system
- `addon`: uses an [addon](./100-addons.md#log) to store logs

The step log endpoint (`GET /api/repos/{repo_id}/logs/{pipeline_number}/{step_id}`) supports `tail=N` for the last N entries, or `offset=N&limit=N` to page through entries in line order. `format=text` returns plain text instead of the default JSON. The response headers `X-Log-Total-Lines` and `X-Log-Returned-Lines` report entry counts; `X-Log-Truncated` indicates whether the response omitted entries.

The database backend fetches only the requested page of log entries. The file and addon backends load the full step log before selecting a page; a bounded response on these backends does not bound the server's memory use.

---

### LOG_STORE_FILE_PATH

- Name: `CHEETAH_LOG_STORE_FILE_PATH`
- Default: none

If [`CHEETAH_LOG_STORE`](#log_store) is:

- `file`: Directory to store logs in
- `addon`: The path to the addon executable

---

### EXPERT_WEBHOOK_HOST

- Name: `CHEETAH_EXPERT_WEBHOOK_HOST`
- Default: none

:::warning
This option is not required in most cases and should only be used if you know what you're doing.
:::

Fully qualified Cheetah server URL, called by the webhooks of the forge. Format: `<scheme>://<host>[/<prefix path>]`.

---

### EXPERT_FORGE_OAUTH_HOST

- Name: `CHEETAH_EXPERT_FORGE_OAUTH_HOST`
- Default: none

:::warning
This option is not required in most cases and should only be used if you know what you're doing.
:::

Fully qualified public forge URL, used if forge url is not a public URL. Format: `<scheme>://<host>[/<prefix path>]`.

---

### FORCE_IGNORE_SERVICE_FAILURE

- Name: `CHEETAH_FORCE_IGNORE_SERVICE_FAILURE`
- Default: true

:::warning
Since v3.14.0, Cheetah can report the status of services and detached steps.
Because these can now fail, until v4.0.0 is released, service failures are ignored by default to preserve backward compatibility.
We encourage you to disable this option and update your pipeline configuration.
:::

---

### GITHUB\_\*

See [GitHub configuration](./12-forges/20-github.md#configuration)

---

### GITEA\_\*

See [Gitea configuration](./12-forges/30-gitea.md#configuration)

---

### BITBUCKET\_\*

See [Bitbucket configuration](./12-forges/50-bitbucket.md#configuration)

---

### GITLAB\_\*

See [GitLab configuration](./12-forges/40-gitlab.md#configuration)
