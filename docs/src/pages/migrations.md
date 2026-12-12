<!-- markdownlint-disable no-duplicate-heading -->

# Migrations

To enhance the usability of Cheetah and meet evolving security standards, occasional migrations are necessary. While we aim to minimize these changes, some are unavoidable. If you experience significant issues during a migration to a new version, please let us know so maintainers can reassess the updates.

## `next`

### User-facing migrations

- (Kubernetes) Deprecated `step` label on pod in favor of new namespaced label `wsoltysiak-byte.github.io/step`. The `step` label will be removed in a future update.
- deprecated `CI_COMMIT_AUTHOR_AVATAR` and `CI_PREV_COMMIT_AUTHOR_AVATAR` env vars in favor of `CI_PIPELINE_AVATAR` and `CI_PREV_PIPELINE_AVATAR`
- deprecated `CI_COMMIT_PRERELEASE` env var in favor of `CI_PIPELINE_RELEASE_PRE`
- deprecated `runs_on` workflow property in favor of `when.status`.

### API changes

- The pipeline model is currently being changed to use nested objects grouped based on the event.
  Following properties are deprecated and should be replaced by the their new counterparts:
  - `title` =>
    - `release.title`: for release events
  - `message` =>
    - `tag_title` for tag events
  - `is_prerelease` => `release.is_prerelease`
  - extraction from `ref` => `tag_title`

### Admin-facing migrations

- changed env var `CHEETAH_CONFIG_SERVICE_ENDPOINT` to `CHEETAH_CONFIG_EXTENSION_ENDPOINT`
- changed env var `CHEETAH_GRPC_VERIFY` to `CHEETAH_GRPC_SKIP_VERIFY`. ⚠️ The env var was inverted before, the naming was fixed. Setting to `true` disables verification.
- (SQLite) A new migration removes old database constraints that can block creating users, configs or secrets.
  It only changes databases that still have them and only runs if `CHEETAH_MIGRATIONS_ALLOW_LONG` is set to `true`.
  It needs free disk space of about twice the size of the database file.

#### Extensions

Extension HTTP calls (as of now the configuration extension) will by default only be allowed to contact external hosts. Set `CHEETAH_EXTENSIONS_ALLOWED_HOSTS` accordingly to allow additional hosts as needed.

### API changes

- The pipeline model has been changed to use nested objects grouped based on the event (e.g. instead of a generic `title` it now uses `pr.title`). Following properties are deprecated and should be replaced by the their new counterparts:
  - `sender` =>
    - `cron` for cron events

### Internal changes

- Renamed the server flag `config-service-endpoint` to `config-extension-endpoint`
- CLI login via browser loopback now sends full IP & Port

## 3.0.0

### User-facing migrations

#### Workflow syntax changes

- `secrets` have been entirely removed in favor of `environment` combined with the `from_secret` syntax ([#4363](https://github.com/wsoltysiak-byte/Cheetah/pull/4363)).
  As `secrets` are just normal env vars which are masked, the goal was to allow them to be declared next to normal env vars and at the same time reduce the keyword syntax count.
  Additionally, the `from_secret` syntax gives more flexibility in naming.
  Whereas beforehand `secrets` where always named after their initial secret name, the `from_secret` reference can now be different.
  Last, one can inject multiple different env vars from the same secret reference.

  2.x:

  ```yaml
  secrets: [my_token]
  ```

  3.x:

  ```yaml
  environment:
    MY_TOKEN:
      from_secret: my_token
  ```

  Learn more about using [secrets](https://github.com/wsoltysiak-byte/Cheetah)

- The `includes` and `excludes` event filter options have been removed
- Previously, env vars have been automatically sanitized to uppercase.
  As this has been confusing, the type-case of the secret definition is now respected ([#3375](https://github.com/wsoltysiak-byte/Cheetah/pull/3375)).
- The `environment` filter option has been removed in favor of `when.evaluate`
- Grouping of steps via `steps.[name].group` should now be done using `steps.[name].depends_on`

#### Environment variables

- Environment variables must now be defined as maps. List definitions are disallowed. ([#4016](https://github.com/wsoltysiak-byte/Cheetah/pull/4016))

  2.x:

  ```yaml
  environment:
    - ENV1=value1
  ```

  3.x:

  ```yaml
  environment:
    ENV1: value1
  ```

The following built-in environment variables have been removed/replaced:

- `CI_COMMIT_URL` has been deprecated in favor of `CI_PIPELINE_FORGE_URL`
- `CI_STEP_FINISHED` as it was empty during execution
- `CI_PIPELINE_FINISHED` as it was empty during execution
- `CI_PIPELINE_STATUS` due to always being set to `success`
- `CI_STEP_STATUS` due to always being set to `success`
- `CHEETAH_WEBHOOK_HOST` in favor of `CHEETAH_EXPERT_WEBHOOK_HOST`

Environment variables which are empty after workflow parsing are not being injected into the build but filtered out beforehand ([#4193](https://github.com/wsoltysiak-byte/Cheetah/pull/4193))

#### Security

- The "gated" option, which restricted which pipelines can start right away without requiring approval, has been replaced by "require-approval" option. Even though this feature ([#3348](https://github.com/wsoltysiak-byte/Cheetah/pull/3348)) was backported to 2.8, no default is explicitly set.
  The new default in 3.0 is to require approval only for forked repositories.
  This allows easier management of dependency bots and other trusted entities having write access to the repository.

#### Former deprecations

The following syntax deprecations will now result in an error:

- `pipeline:` ([#3916](https://github.com/wsoltysiak-byte/Cheetah/pull/3916))
- `platform:` ([#3916](https://github.com/wsoltysiak-byte/Cheetah/pull/3916))
- `branches:` ([#3916](https://github.com/wsoltysiak-byte/Cheetah/pull/3916))

#### CLI changes

The following restructuring was done to achieve a more consistent grouping:

| Old Command                                 | New Command                                 |
| ------------------------------------------- | ------------------------------------------- |
| `cheetah-cli registry`                   | `cheetah-cli repo registry`              |
| `cheetah-cli secret --global`            | `cheetah-cli admin secret`               |
| `cheetah-cli user`                       | `cheetah-cli admin user`                 |
| `cheetah-cli log-level`                  | `cheetah-cli admin log-level`            |
| `cheetah-cli secret --organization`      | `cheetah-cli org secret`                 |
| `cheetah-cli deploy`                     | `cheetah-cli pipeline deploy`            |
| `cheetah-cli log`                        | `cheetah-cli pipeline log`               |
| `cheetah-cli cron`                       | `cheetah-cli repo cron`                  |
| `cheetah-cli secret --repository`        | `cheetah-cli repo secret`                |
| `cheetah-cli pipeline logs`              | `cheetah-cli pipeline log show`          |
| `cheetah-cli (registry,secret,...) info` | `cheetah-cli (registry,secret,...) show` |

([#4467](https://github.com/wsoltysiak-byte/Cheetah/pull/4467) and [#4481](https://github.com/wsoltysiak-byte/Cheetah/pull/4481))

#### API changes

- Removed deprecated `registry/` endpoint. Use `registries`, `/authorize/token`

#### Miscellaneous

- For `cheetah-cli` containers, `/cheetah` has been set as the default `workdir`

- Plugin filters for secrets (in the "secrets" repo settings) can now validate against tags.
  Additionally, the description has been updated to reflect that these filters only apply to plugins ([#4069](https://github.com/wsoltysiak-byte/Cheetah/pull/4069)).

- SDK changes:
  - The SDK fields `start_time`, `end_time`, `created_at`, `started_at`, `finished_at` and `reviewed_at` have been renamed to `started`, `finished`, `created`, `started`, `finished`, `reviewed` ([#3968](https://github.com/wsoltysiak-byte/Cheetah/pull/3968))
  - The `trusted` field of the repo model was changed from `boolean` to `object` ([#4025](https://github.com/wsoltysiak-byte/Cheetah/pull/4025))

- CRON definitions now follow standard Linux syntax without seconds. An automatic migration will attempt to update your
  settings - ensure the update completes successfully.

  Example definition for a CRON job running at 8 am daily:

  2.x:

  ```sh
  0 0 8 * * *
  ```

  3.x:

  ```sh
  0 8 * * *
  ```

- Native Let's Encrypt certificate support has been dropped as it was almost unused and causing frequent issues.
  Let's Encrypt needs to be set up standalone now. The SSL key pair can still be used in `CHEETAH_SERVER_CERT` and `CHEETAH_SERVER_KEY` as an alternative to using a reverse proxy for TLS termination. ([#4541](https://github.com/wsoltysiak-byte/Cheetah/pull/4541))

- The filename of the CLI binary changed for DEB and RPM packages, it is now called `cheetah-cli` instead of `cheetah`.

### Admin-facing migrations

#### Updated tokens

The Webhook tokens have been changed for enhanced security and therefore existing repositories need to be updated using the `Repair all` button in the admin settings ([#4013](https://github.com/wsoltysiak-byte/Cheetah/pull/4013)).

#### Image tags

- The `latest` tag has been dropped to avoid accidental major version upgrades.
  A dedicated semver tag specification must be used, i.e., either a fixed version (like `v3.0.0`) or a rolling tag (e.g. `v3.0` or `v3`).

- Previously, some (official) plugins were granted the `privileged` option by default to allow simplified usage.
  To streamline this process and enhance security transparency, no plugin is granted the `privileged` options by default anymore.
  To allow the use of these plugins in >= 3.0, they must be set explicitly through `CHEETAH_PLUGINS_PRIVILEGED` on the admin side.
  This change mainly impacts the use of the `woodpeckerci/plugin-docker-buildx` plugin, which now will not work anymore unless explicitly listed through this env var ([#4053](https://github.com/wsoltysiak-byte/Cheetah/pull/4053))

- Environment variable deprecations:

  | Deprecated Variable              | New Variable                         |
  | -------------------------------- | ------------------------------------ |
  | `CHEETAH_LOG_XORM`            | `CHEETAH_DATABASE_LOG`            |
  | `CHEETAH_LOG_XORM_SQL`        | `CHEETAH_DATABASE_LOG_SQL`        |
  | `CHEETAH_FILTER_LABELS`       | `CHEETAH_AGENT_LABELS`            |
  | `CHEETAH_ESCALATE`            | `CHEETAH_PLUGINS_PRIVILEGED`      |
  | `CHEETAH_DEFAULT_CLONE_IMAGE` | `CHEETAH_DEFAULT_CLONE_PLUGIN`    |
  | `CHEETAH_DEV_OAUTH_HOST`      | `CHEETAH_EXPERT_FORGE_OAUTH_HOST` |
  | `CHEETAH_DEV_GITEA_OAUTH_URL` | `CHEETAH_EXPERT_FORGE_OAUTH_HOST` |
  | `CHEETAH_ROOT_PATH`           | `CHEETAH_HOST`                    |
  | `CHEETAH_ROOT_URL`            | `CHEETAH_HOST`                    |

- The resource limit settings for the "docker" backend were moved from the server into agent configuration.
  This allows setting limits on an agent-level which allows greater resource definition granularity ([#3174](https://github.com/wsoltysiak-byte/Cheetah/pull/3174))

- "Kubernetes" backend: previously the image pull secret name was hard-coded to `regcred`.
  To allow more flexibility and specifying multiple pull secrets, the default has been removed.
  Image pull secrets must now be set explicitly via env var `CHEETAH_BACKEND_K8S_PULL_SECRET_NAMES` ([#4005](https://github.com/wsoltysiak-byte/Cheetah/pull/4005))

- Webhook signatures now use the `rfc9421` protocol

- Git is now the only officially supported SCM.
  No others were supported previously, but the existence of the env var `CI_REPO_SCM` indicated that others might be.
  The env var has now been removed including unused code associated with it. ([#4346](https://github.com/wsoltysiak-byte/Cheetah/pull/4346))

#### Rootless images

Cheetah now supports running rootless images by adjusting the entrypoints and directory permissions in the containers in a way that allows non-privileged users to execute tasks.

In addition, all images published by Cheetah (Server, Agent, CLI) now use a non-privileged user (`cheetah` with UID and GID `1000`) by default. If you have volumes attached to the containers, you may need to change the ownership of these directories from `root` to `cheetah` by executing `chown -R 1000:1000 <mount dir>`.

:::info
The agent image must remain rootful by default to be able to mount the Docker socket when Cheetah is used with the `docker` backend.
The helm chart will start to use a non-privileged user by utilizing `securityContext`.
Running a completely rootless agent with the `docker` backend may be possible by using a rootless docker daemon.
However, this requires more work and is currently not supported.
:::

## 2.7.2

To secure your instance, set `CHEETAH_PLUGINS_PRIVILEGED` to only allow specific versions of the `woodpeckerci/plugin-docker-buildx` plugin, use version 5.0.0 or above. This prevents older, potentially unstable versions from being privileged.

For example, to allow only version 5.0.0, use:

```bash
CHEETAH_PLUGINS_PRIVILEGED=woodpeckerci/plugin-docker-buildx:5.0.0
```

To allow multiple versions, you can separate them with commas:

```bash
CHEETAH_PLUGINS_PRIVILEGED=woodpeckerci/plugin-docker-buildx:5.0.0,woodpeckerci/plugin-docker-buildx:5.1.0
```

This setup ensures only specified, stable plugin versions are given privileged access.

Read more about it in [#4213](https://github.com/wsoltysiak-byte/Cheetah/pull/4213)

## 2.0.0

- Dropped deprecated `CI_BUILD_*`, `CI_PREV_BUILD_*`, `CI_JOB_*`, `*_LINK`, `CI_SYSTEM_ARCH`, `CI_REPO_REMOTE` built-in environment variables
- Deprecated `platform:` filter in favor of `labels:`, [read more](/docs/usage/workflow-syntax#filter-by-platform)
- Secrets `event` property was renamed to `events` and `image` to `images` as both are lists. The new property `events` / `images` has to be used in the api. The old properties `event` and `image` were removed.
- The secrets `plugin_only` option was removed. Secrets with images are now always only available for plugins using listed by the `images` property. Existing secrets with a list of `images` will now only be available to the listed images if they are used as a plugin.
- Removed `build` alias for `pipeline` command in CLI
- Removed `ssh` backend. Use an agent directly on the SSH machine using the `local` backend.
- Removed `/hook` and `/stream` API paths in favor of `/api/(hook|stream)`. You may need to use the "Repair repository" button in the repo settings or "Repair all" in the admin settings to recreate the forge hook.
- Removed `CHEETAH_DOCS` config variable
- Renamed `link` to `url` (including all API fields)
- Deprecated `CI_COMMIT_URL` env var, use `CI_PIPELINE_FORGE_URL`

## 1.0.0

- The signature used to verify extension calls (like those used for the [config-extension](/docs/next/usage/extensions/configuration-extension)) done by the Cheetah server switched from using a shared-secret HMac to an ed25519 key-pair. Read more about it at the [config-extensions](/docs/next/usage/extensions/configuration-extension) documentation.
- Refactored support for old agent filter labels and expressions. Learn how to use the new [filter](/docs/usage/workflow-syntax#labels)
- Renamed step environment variable `CI_SYSTEM_ARCH` to `CI_SYSTEM_PLATFORM`. Same applies for the cli exec variable.
- Renamed environment variables `CI_BUILD_*` and `CI_PREV_BUILD_*` to `CI_PIPELINE_*` and `CI_PREV_PIPELINE_*`, old ones are still available but deprecated
- Renamed environment variables `CI_JOB_*` to `CI_STEP_*`, old ones are still available but deprecated
- Renamed environment variable `CI_REPO_REMOTE` to `CI_REPO_CLONE_URL`, old is still available but deprecated
- Renamed environment variable `*_LINK` to `*_URL`, old ones are still available but deprecated
- Renamed API endpoints for pipelines (`<owner>/<repo>/builds/<buildId>` -> `<owner>/<repo>/pipelines/<pipelineId>`), old ones are still available but deprecated
- Updated Prometheus gauge `build_*` to `pipeline_*`
- Updated Prometheus gauge `*_job_*` to `*_step_*`
- Renamed config env `CHEETAH_MAX_PROCS` to `CHEETAH_MAX_WORKFLOWS` (still available as fallback) <!-- cspell:ignore PROCS -->
- The pipelines are now also read from `.yaml` files, the new default order is `.cheetah/*.yml` and `.cheetah/*.yaml` (without any prioritization) -> `.cheetah.yml` -> `.cheetah.yaml`
- Dropped support for [Coding](https://coding.net/), [Gogs](https://gogs.io) and Bitbucket Server (Stash).
- `/api/queue/resume` & `/api/queue/pause` endpoint methods were changed from `GET` to `POST`
- rename `pipeline:` key in your workflow config to `steps:`
- If you want to migrate old logs to the new format, watch the error messages on start. If there are none we are good to go, else you have to plan a migration that can take hours. Set `CHEETAH_MIGRATIONS_ALLOW_LONG` to true and let it run.
- Using `repo-id` in favor of `owner/repo` combination
  - :warning: The api endpoints `/api/repos/{owner}/{repo}/...` were replaced by new endpoints using the repos id `/api/repos/{repo-id}`
  - To find the id of a repo use the `/api/repos/lookup/{repo-full-name-with-slashes}` endpoint.
  - The existing badge endpoint `/api/badges/{owner}/{repo}` will still work, but whenever possible try to use the new endpoint using the `repo-id`: `/api/badges/{repo-id}`.
  - The UI urls for a repository changed from `/repos/{owner}/{repo}/...` to `/repos/{repo-id}/...`. You will be redirected automatically when using the old url.
  - The cheetah-go api-client is now using the `repo-id` instead of `owner/repo` for all functions
- Using `org-id` in favour of `owner` name
  - :warning: The api endpoints `/api/orgs/{owner}/...` were replaced by new endpoints using the orgs id `/api/repos/{org-id}`
  - To find the id of orgs use the `/api/orgs/lookup/{org_full_name}` endpoint.
  - The UI urls for a organization changed from `/org/{owner}/...` to `/orgs/{org-id}/...`. You will be redirected automatically when using the old url.
  - The cheetah-go api-client is now using the `org-id` instead of `org name` for all functions
- The `command:` field has been removed from steps. If you were using it, please check if the entrypoint of the image you used is a shell.
  - If it is a shell, simply rename `command:` to `commands:`.
  - If it's not, you need to prepend the entrypoint before and also rename it (e.g., `commands: <entrypoint> <cmd>`).

## 0.15.0

- Default value for custom pipeline path is now empty / un-set which results in following resolution:

  `.cheetah/*.yml` -> `.cheetah.yml` -> `.drone.yml`

  Only projects created after updating will have an empty value by default. Existing projects will stick to the current pipeline path which is `.drone.yml` in most cases.

  Read more about it at the [Project Settings](/docs/usage/project-settings#pipeline-path)

- From version `0.15.0` ongoing there will be three types of docker images: `latest`, `next` and `x.x.x` with an alpine variant for each type like `latest-alpine`.
  If you used `latest` before to try pre-release features you should switch to `next` after this release.

- Dropped support for `DRONE_*` environment variables. The according `CHEETAH_*` variables must be used instead.
  Additionally some alternative namings have been removed to simplify maintenance:
  - `CHEETAH_AGENT_SECRET` replaces `CHEETAH_SECRET`, `DRONE_SECRET`, `CHEETAH_PASSWORD`, `DRONE_PASSWORD` and `DRONE_AGENT_SECRET`.
  - `CHEETAH_HOST` replaces `DRONE_HOST` and `DRONE_SERVER_HOST`.
  - `CHEETAH_DATABASE_DRIVER` replaces `DRONE_DATABASE_DRIVER` and `DATABASE_DRIVER`.
  - `CHEETAH_DATABASE_DATASOURCE` replaces `DRONE_DATABASE_DATASOURCE` and `DATABASE_CONFIG`.

- Dropped support for `DRONE_*` environment variables in pipeline steps. Pipeline meta-data can be accessed with `CI_*` variables.
  - `CI_*` prefix replaces `DRONE_*`
  - `CI` value is now `cheetah`
  - `DRONE=true` has been removed
  - Some variables got deprecated and will be removed in future versions. Please migrate to the new names. Same applies for `DRONE_` of them.
    - CI_ARCH => use CI_SYSTEM_ARCH
    - CI_COMMIT => CI_COMMIT_SHA
    - CI_TAG => CI_COMMIT_TAG
    - CI_PULL_REQUEST => CI_COMMIT_PULL_REQUEST
    - CI_REMOTE_URL => use CI_REPO_REMOTE
    - CI_REPO_BRANCH => use CI_REPO_DEFAULT_BRANCH
    - CI_PARENT_BUILD_NUMBER => use CI_BUILD_PARENT
    - CI_BUILD_TARGET => use CI_BUILD_DEPLOY_TARGET
    - CI_DEPLOY_TO => use CI_BUILD_DEPLOY_TARGET
    - CI_COMMIT_AUTHOR_NAME => use CI_COMMIT_AUTHOR
    - CI_PREV_COMMIT_AUTHOR_NAME => use CI_PREV_COMMIT_AUTHOR
    - CI_SYSTEM => use CI_SYSTEM_NAME
    - CI_BRANCH => use CI_COMMIT_BRANCH
    - CI_SOURCE_BRANCH => use CI_COMMIT_SOURCE_BRANCH
    - CI_TARGET_BRANCH => use CI_COMMIT_TARGET_BRANCH

  For all available variables and their descriptions have a look at [built-in-environment-variables](/docs/usage/environment#built-in-environment-variables).

- Prometheus metrics have been changed from `drone_*` to `cheetah_*`

- Base path has moved from `/var/lib/drone` to `/var/lib/cheetah`

- Default workspace base path has moved from `/drone` to `/cheetah`

- Default SQLite database location has changed:
  - `/var/lib/drone/drone.sqlite` -> `/var/lib/cheetah/cheetah.sqlite`
  - `drone.sqlite` -> `cheetah.sqlite`

- Plugin Settings moved into `settings` section:

  ```diff
   steps:
   something:
     image: my/plugin
  -  setting1: foo
  -  setting2: bar
  +  settings:
  +    setting1: foo
  +    setting2: bar
  ```

- `CHEETAH_DEBUG` option for server and agent got removed in favor of `CHEETAH_LOG_LEVEL=debug`

- Remove unused server flags which can safely be removed from your server config: `CHEETAH_QUIC`, `CHEETAH_GITHUB_SCOPE`, `CHEETAH_GITHUB_GIT_USERNAME`, `CHEETAH_GITHUB_GIT_PASSWORD`, `CHEETAH_GITHUB_PRIVATE_MODE`, `CHEETAH_GITEA_GIT_USERNAME`, `CHEETAH_GITEA_GIT_PASSWORD`, `CHEETAH_GITEA_PRIVATE_MODE`, `CHEETAH_GITLAB_GIT_USERNAME`, `CHEETAH_GITLAB_GIT_PASSWORD`, `CHEETAH_GITLAB_PRIVATE_MODE`

- Dropped support for manually setting the agents platform with `CHEETAH_PLATFORM`. The platform is now automatically detected.

- Use `CHEETAH_STATUS_CONTEXT` instead of the deprecated options `CHEETAH_GITHUB_CONTEXT` and `CHEETAH_GITEA_CONTEXT`.

## 0.14.0

No breaking changes

## From Drone

:::warning
Migration from Drone is only possible if you were running Drone <= v0.8.
:::

1. Make sure you are already running Drone v0.8
2. Upgrade to Cheetah v0.14.4, migration will be done during startup
3. Upgrade to the latest Cheetah version. Pay attention to the breaking changes listed above.
