---
toc_max_heading_level: 3
---

# Agent

Agents are configured by the command line or environment variables. At the minimum you need the following information:

```ini
CHEETAH_SERVER=localhost:9000
CHEETAH_AGENT_SECRET="your-shared-secret-goes-here"
```

The following are automatically set and can be overridden:

- `CHEETAH_HOSTNAME` if not set, becomes the OS' hostname
- `CHEETAH_MAX_WORKFLOWS` if not set, defaults to 1

## Workflows per agent

By default, the maximum workflows that are executed in parallel on an agent is 1. If required, you can add `CHEETAH_MAX_WORKFLOWS` to increase your parallel processing for an agent.

```ini
CHEETAH_SERVER=localhost:9000
CHEETAH_AGENT_SECRET="your-shared-secret-goes-here"
CHEETAH_MAX_WORKFLOWS=4
```

On multi-socket Linux hosts, see [scaling Docker agents across NUMA nodes](./41-numa-scale.md) to split workflow slots across dedicated daemons.

## Hardware profile

On an M4 Pro with 32 GB of unified memory, opt in with `--profile mac-m4-pro-32gb` or `CHEETAH_PROFILE=mac-m4-pro-32gb` (`WOODPECKER_PROFILE` is also accepted). Explicit command-line flags and environment variables still override profile defaults. Without a profile, the usual defaults apply.

The profile sets four parallel workflows, buffers up to 64 log entries, and enables Docker workspace tmpfs with a 2 GiB limit on Linux Docker hosts. It sets a build cache cap of 16 GiB, a Git mirror cap of 8 GiB, and Microsandbox resources of 2 CPUs and 2048 MB per workflow. It also sets the Docker warm pool limits to four containers total, one per image, and a five-minute idle timeout. The warm pool stays disabled unless you enable it, and only allowlisted images can use it.

## Agent registration

When the agent starts it connects to the server using the token from `CHEETAH_AGENT_SECRET`. The server identifies the agent and registers the agent in its database if it wasn't connected before.

Also see [security boundaries](../../20-usage/17-security-boundaries.md#agents-and-backends).

There are two types of tokens to connect an agent to the server:

### Using system token

A _system token_ is a token that is used system-wide, e.g. when you set the same token in `CHEETAH_AGENT_SECRET` on both the server and the agents.

In that case registration process would be as following:

1. The first time the agent communicates with the server, it is using the system token
1. The server registers the agent in its database if not done before and generates a unique ID which is then sent back to the agent
1. The agent stores the received ID in a file (configured by `CHEETAH_AGENT_CONFIG_FILE`)
1. At the following startups, the agent uses the system token **and** its received ID to identify itself to the server

### Using agent token

An _agent token_ is a token that is used by only one particular agent. This unique token is applied to the agent by `CHEETAH_AGENT_SECRET`.

To get an _agent token_ you have to register the agent manually in the server using the UI:

1. The administrator registers a new agent manually at `Settings -> Agents -> Add agent`
   ![Agent creation](./new-agent-registration.png)
   ![Agent created](./new-agent-created.png)
1. The generated token from the previous step has to be provided to the agent using `CHEETAH_AGENT_SECRET`
1. The agent will connect to the server using the provided token and will update its status in the UI:
   ![Agent connected](./new-agent-connected.png)

## Agent filters

Labels set with [`CHEETAH_AGENT_LABELS`](#agent_labels) are reported by the agent itself. An agent can therefore claim any label it likes, which makes them unsuitable to restrict what an agent is allowed to pick up.

_Agent filters_ are the server-side counterpart: they are stored in the server database and are applied by the server every time the agent asks for work. An agent cannot see, change or drop them.

Filters use the same syntax as agent labels:

- `key=value` matches workflows whose label `key` is `value`
- `key=*` matches workflows with any value for `key`
- `!key=value` additionally requires the workflow to have that label set and matched

Filters are managed as a key-value list in the UI when creating or editing an agent:

- instance-wide agents at `Settings -> Agents`
- organization agents at `Organization settings -> Agents`
- personal agents at `User settings -> Agents`

If a filter uses the same key as a label reported by the agent, the filter wins.

:::info
Changes to the filters of an agent apply the next time that agent requests a workflow.
:::

Organization and personal agents always get the `org-id` filter enforced on top of the configured filters, so they can never pick up workflows of another organization.

### Organization agents only

By default, instance-wide agents can also pick up workflows of an organization. To run them only on the organization's own agents, enable the option at:

- `Organization settings -> Agents` for organizations
- `User settings -> Agents` for personal repositories

Instance-wide agents and agents of other organizations then never pick up these workflows. If no organization agent is online, the workflows stay pending.

:::info
The option applies to pipelines started after it was changed. Workflows already waiting in the queue keep their previous behavior.
:::

## Git mirror

By default every workflow clones its repository with the injected clone step. With the agent Git mirror the agent keeps a bare mirror of each repository on the host and fills the workflow workspace from it, so a repeated clone fetches only new objects from the forge, and a commit the mirror already has needs no network at all. It is off by default and needs `git` on the agent's `PATH`.

```ini
CHEETAH_AGENT_GIT_MIRROR=true
CHEETAH_AGENT_GIT_MIRROR_DIR=/var/cache/cheetah/git-mirror
CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE=20g
```

Scope and limits:

- It applies to `plugin-git` clone steps (such as the default clone step) on the **local backend**, whose workspace is a directory on the agent host. The Docker and Kubernetes backends keep using `plugin-git`; nothing is mounted into containers.
- Each repository has its own mirror directory, named by a SHA-256 of the forge, repository ID and clone URL. Workspaces are filled by a plain fetch from that one mirror (no alternates or hardlinks), so objects of one repository never appear in another repository's workspace.
- Clone credentials are passed to the fetch through a transient Git credential helper and the environment of that one process. They are never written to the mirror, its Git config, the remote URL or the step log.
- The directory is private to one agent process (locking is in-process). All workflows on that agent, and anything running as the same user, can access it. This is not a security boundary: use it only with the local backend and workflows you trust (see [local backend](./11-backends/30-local.md)).
- Supported: HTTP and HTTPS remotes (TLS is verified by Git), commit SHAs, refs, tags, force-pushed branches and shallow clones. Unsupported clone settings (e.g. `sparse`, `use_ssh`, `skip_verify`), repositories with submodules or LFS when those are enabled, and any mirror error fall back to the normal clone in the same step. The workspace is independent of the cache; modifying it does not change the cache.
- A mirror holds the full history of all branches and tags, so its first clone can take longer than a shallow clone; later clones are fast.
- A mirror that is invalid or fails `git fsck` after an error is removed automatically and recreated by the next clone. To reset by hand, stop the agent and remove the affected entry or the whole cache directory.

Also see the [registry mirror](./35-registry-mirror.md) for caching container images.

## Environment variables

### SERVER

- Name: `CHEETAH_SERVER`
- Default: `localhost:9000`

Configures gRPC address to the server. If you want to use an unix socket add `unix://` prefix and the path.

---

### AGENT_SECRET

- Name: `CHEETAH_AGENT_SECRET`
- Default: none

A shared secret used by server and agents to authenticate communication. A secret can be generated by `openssl rand -hex 32`.

---

### AGENT_SECRET_FILE

- Name: `CHEETAH_AGENT_SECRET_FILE`
- Default: none

Read the value for `CHEETAH_AGENT_SECRET` from the specified filepath, e.g. `/etc/cheetah/agent-secret.conf`

---

### LOG_LEVEL

- Name: `CHEETAH_LOG_LEVEL`
- Default: `info`

Configures the logging level. Possible values are `trace`, `debug`, `info`, `warn`, `error`, `fatal`, `panic`, `disabled` and empty.

---

### TRACE_PIPELINE_TIMING

- Name: `CHEETAH_TRACE_PIPELINE_TIMING`
- Default: `false`

Writes workflow and step lifecycle timings (`Next`, workflow setup, step start and exit, image preparation, `Done`) to stderr as one JSON object per line, independent of the log level. Timestamps are monotonic nanoseconds since process start and can only be compared within one process.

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

### HOSTNAME

- Name: `CHEETAH_HOSTNAME`
- Default: none

Configures the agent hostname.

---

### AGENT_CONFIG_FILE

- Name: `CHEETAH_AGENT_CONFIG_FILE`
- Default: `/etc/cheetah/agent.conf`

Configures the path of the agent config file.

---

### MAX_WORKFLOWS

- Name: `CHEETAH_MAX_WORKFLOWS`
- Default: `1`

Configures the number of parallel workflows.

---

### AGENT_SINGLE_WORKFLOW

- Name: `CHEETAH_AGENT_SINGLE_WORKFLOW`
- Default: `false`

Configures the agent to exit (shutdown) after executing one workflow. When configured,
`CHEETAH_MAX_WORKFLOWS` is forced to 1.

This one-shot mode is useful in ephemeral environments that are provisioned on demand
by external automation — for example, when an autoscaler spins up a dedicated machine. In these setups, the agent starts, executes exactly one workflow, and exits, allowing the environment to be cleanly torn down afterward.

---

### AGENT_GIT_MIRROR

- Name: `CHEETAH_AGENT_GIT_MIRROR` (alias `WOODPECKER_AGENT_GIT_MIRROR`)
- Default: `false`

Enables the [Git mirror](#git-mirror).

---

### AGENT_GIT_MIRROR_DIR

- Name: `CHEETAH_AGENT_GIT_MIRROR_DIR` (alias `WOODPECKER_AGENT_GIT_MIRROR_DIR`)
- Default: `$XDG_CACHE_HOME/cheetah/git-mirror` (the OS user cache directory, e.g. `~/.cache/cheetah/git-mirror` on Linux)

Directory of the Git mirror cache. It must be private to the agent's user.

---

### AGENT_GIT_MIRROR_MAX_SIZE

- Name: `CHEETAH_AGENT_GIT_MIRROR_MAX_SIZE` (alias `WOODPECKER_AGENT_GIT_MIRROR_MAX_SIZE`)
- Default: unlimited

Soft limit for the cache size: a number of bytes, or with a `k`, `m`, `g` or `t` suffix (binary units, e.g. `20g` is 20 GiB). When exceeded, the agent evicts least recently used entries that are not in use. The entry just used is kept even if it alone exceeds the limit. This is best effort, so the cache can temporarily exceed the limit.

---

### AGENT_LABELS

- Name: `CHEETAH_AGENT_LABELS`
- Default: none

Configures custom labels for the agent, to let workflows filter by it.
Use a list of key-value pairs like `key=value,second-key=*`. `*` can be used as a wildcard.
If you use `!` as key prefix it is mandatory for the workflow to have that label set (without !) set and matched.
By default, agents provide four additional labels `platform=os/arch`, `hostname=my-agent`, `backend=my-backend` and `repo=*` which can be overwritten if needed.
To learn how labels work, check out the [pipeline syntax page](../../20-usage/20-workflow-syntax.md#labels).

Labels set here are reported by the agent and can be overruled by the server-side [agent filters](#agent-filters).

---

### HEALTHCHECK

- Name: `CHEETAH_HEALTHCHECK`
- Default: `true`

Enable healthcheck endpoint.

---

### HEALTHCHECK_ADDR

- Name: `CHEETAH_HEALTHCHECK_ADDR`
- Default: `:3000`

Configures healthcheck endpoint address.

---

### KEEPALIVE_TIME

- Name: `CHEETAH_KEEPALIVE_TIME`
- Default: none

After a duration of this time of no activity, the agent pings the server to check if the transport is still alive.

---

### KEEPALIVE_TIMEOUT

- Name: `CHEETAH_KEEPALIVE_TIMEOUT`
- Default: `20s`

After pinging for a keepalive check, the agent waits for a duration of this time before closing the connection if no activity.

---

### GRPC_SECURE

- Name: `CHEETAH_GRPC_SECURE`
- Default: `false`

Configures if the connection to `CHEETAH_SERVER` should be made using a secure transport (tls).

---

### GRPC_SKIP_VERIFY

- Name: `CHEETAH_GRPC_SKIP_VERIFY`
- Default: `true`

Configures if the gRPC server certificate should be verified, only valid when `CHEETAH_GRPC_SECURE` is `true`.

---

## RETRY_TIMEOUT

- Name: `CHEETAH_RETRY_TIMEOUT`
- Default: `2m`

Set how long the agent keeps retrying to reconnect to the server after the gRPC connection is lost before giving up.

:::warning
If set to 0 we retry forever.
:::

---

## LOG_ENTRY_STREAM_BUFFER_SIZE

- Name: `CHEETAH_LOG_ENTRY_STREAM_BUFFER_SIZE`
- Default: `100`

Set how many log lines an agent can buffer before it blocks io.Pipe, expect logentries to reach 1 MB in worst case.
If used with local backend, tis can increase your performance in special cases significantly.

:::warning
If set to 0 we are always blocking.
:::

---

### BACKEND

- Name: `CHEETAH_BACKEND`
- Default: `auto-detect`

Configures the backend engine to run pipelines on. Possible values are `auto-detect`, `docker`, `local` or `kubernetes`.

### BACKEND_DOCKER\_\*

See [Docker backend configuration](./11-backends/10-docker.md#environment-variables)

---

### BACKEND_K8S\_\*

See [Kubernetes backend configuration](./11-backends/20-kubernetes.md#environment-variables)

---

### BACKEND_LOCAL\_\*

See [Local backend configuration](./11-backends/30-local.md#environment-variables)

### Advanced Settings

:::warning
Only change these If you know what you do.
:::

#### CONNECT_RETRY_COUNT

- Name: `CHEETAH_CONNECT_RETRY_COUNT`
- Default: `5`

Configures number of times agent retries to connect to the server.

#### CONNECT_RETRY_DELAY

- Name: `CHEETAH_CONNECT_RETRY_DELAY`
- Default: `2s`

Configures delay between agent connection retries to the server.
