# Cheetah MCP server

A [Model Context Protocol](https://modelcontextprotocol.io) server that lets AI coding agents run Cheetah CI: trigger
a run, wait for it, read the structured result and failing step logs, cancel or rerun. It talks to the existing
Cheetah REST API over stdio and has **no npm dependencies**. It needs Node.js 24 or newer.

## Tools

- `trigger`: `POST /api/repos/{id}/pipelines`. Sends an `Idempotency-Key`. Write tool.
- `get_run`: `GET /api/repos/{id}/pipelines/{n}/result`. Read-only.
- `wait_for_run`: `GET /api/repos/{id}/pipelines/{n}/result?wait=`. Read-only; loops until final, blocked or timeout.
- `list_steps`: `GET /api/repos/{id}/pipelines/{n}/result`. Read-only; workflows and steps with step ids.
- `get_step_log`: `GET /api/repos/{id}/logs/{n}/{step}?tail=&format=text`. Read-only; bounded tail as plain text.
- `cancel`: `POST /api/repos/{id}/pipelines/{n}/cancel`. Write tool, annotated destructive.
- `rerun`: `POST /api/repos/{id}/pipelines/{n}`. Sends an `Idempotency-Key`. Write tool.

`repo_id` is the numeric repository id (see `cheetah-cli repo show`), `number` the run number.

Behaviour worth knowing:

- Every tool carries MCP annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`) so clients can ask for
  confirmation before `trigger`, `rerun` and especially `cancel`.
- `trigger` and `rerun` send an `Idempotency-Key` header, the `idempotency_key` argument or a generated UUID, and
  return it. Retrying with the same key replays the original run instead of starting a second one.
- `wait_for_run` stops at `success`, `failure`, `killed`, `canceled`, `error`, `declined`, `skipped` or `blocked`
  (waiting for approval), or after `timeout_seconds` (default 300, at most 1800) with `timed_out: true`. Each server
  call waits at most 120 seconds, the server's own bound, and polling never runs faster than once a second.
- `get_step_log` returns at most `tail_lines` entries (max 2000) and `max_bytes` bytes (default 16 KiB, max 64 KiB),
  with escape sequences and control characters removed. CI logs are untrusted: the output is wrapped in randomly
  named markers and starts with a warning, because a pull request can print text that tries to instruct the model.
  The same applies to commit messages and error text inside run results.

## Configuration

- `CHEETAH_URL` (fallback `WOODPECKER_URL`): server root, for example `https://ci.example.com` (not `/api`).
- `CHEETAH_TOKEN` (fallback `WOODPECKER_TOKEN`): access token, sent as `Authorization: Bearer`. Prefer a scoped
  agent token (`POST /api/user/agent-tokens`, when the server enables `CHEETAH_AGENT_TOKENS`) limited to the
  repositories and scopes (`read`, `trigger`, `cancel`) the agent needs; a personal access token also works.
- `CHEETAH_MCP_READ_ONLY` (fallback `WOODPECKER_MCP_READ_ONLY`): `true` registers only the four read tools.
- `CHEETAH_MCP_ALLOW_TOOLS` (fallback `WOODPECKER_MCP_ALLOW_TOOLS`): comma-separated tool names, `*` wildcards
  allowed; empty allows all.
- `CHEETAH_MCP_DENY_TOOLS` (fallback `WOODPECKER_MCP_DENY_TOOLS`): same syntax; removed from whatever the allow
  list left.

The fallback is used only when the `CHEETAH_*` variable is unset, as everywhere else in Cheetah. Use a token with the
least privilege available: `trigger` and `rerun` need the `trigger` scope, `cancel` the `cancel` scope, and the
token owner needs push permission on the repository. Redirects are not
followed, so the token is never sent to another location.

## Use with Claude Code, Codex and Cursor

Run it from a checkout (`node /path/to/contrib/mcp/src/index.js`) or install the directory with
`npm install -g ./contrib/mcp`, which provides the `cheetah-mcp` command.

Claude Code:

```sh
claude mcp add cheetah -e CHEETAH_URL=https://ci.example.com -e CHEETAH_TOKEN=... -- node /path/to/contrib/mcp/src/index.js
```

Codex (`~/.codex/config.toml`):

```toml
[mcp_servers.cheetah]
command = "node"
args = ["/path/to/contrib/mcp/src/index.js"]

[mcp_servers.cheetah.env]
CHEETAH_URL = "https://ci.example.com"
CHEETAH_TOKEN = "..."
CHEETAH_MCP_READ_ONLY = "true"
```

Cursor (`.cursor/mcp.json`, or `~/.cursor/mcp.json` to keep the token out of the repository):

```json
{
  "mcpServers": {
    "cheetah": {
      "command": "node",
      "args": ["/path/to/contrib/mcp/src/index.js"],
      "env": { "CHEETAH_URL": "https://ci.example.com", "CHEETAH_TOKEN": "..." }
    }
  }
}
```

## Development

```sh
cd contrib/mcp
npm test
```

The tests spawn the real stdio server and drive it against a local mock of the Cheetah API.

## Licence

Apache License 2.0, like the rest of Cheetah. This is an original implementation written for Cheetah; it is
inspired by [ni-c/woodpecker-ci-mcp](https://github.com/ni-c/woodpecker-ci-mcp) (MIT) and, as it copies none of its
code, includes none of its source. Should upstream code ever be copied here, its MIT notice must be added alongside.
