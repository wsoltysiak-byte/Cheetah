#!/usr/bin/env bash
set -euo pipefail

bundle_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_dir=$(cd -- "$bundle_dir/../../.." && pwd)

usage() {
  printf 'Usage: %s [--rebuild] [path/to/cheetah-m4-pro.env]\n' "${0##*/}"
}

env_file=
rebuild=false
while (($#)); do
  case $1 in
    --rebuild) rebuild=true ;;
    -h|--help) usage; exit 0 ;;
    -*) usage >&2; exit 2 ;;
    *)
      if [[ -n $env_file ]]; then usage >&2; exit 2; fi
      env_file=$1
      ;;
  esac
  shift
done

env_file=${env_file:-"$bundle_dir/cheetah-m4-pro.env"}
# Do not search PATH for a relative Bash source file.
[[ $env_file = /* ]] || env_file=$PWD/$env_file
if [[ ! -r $env_file ]]; then
  printf 'Cannot read %s. Copy %s and fill in the forge and agent credentials.\n' \
    "$env_file" "$bundle_dir/cheetah-m4-pro.env.example" >&2
  exit 1
fi

umask 077
set -a
# Source only operator-owned configuration; this file is Bash code.
source "$env_file"
set +a
export CHEETAH_PROFILE="${CHEETAH_PROFILE:-mac-m4-pro-32gb}"

bin_dir=$bundle_dir/bin
server=$bin_dir/cheetah-server
agent=$bin_dir/cheetah-agent
if $rebuild || [[ ! -x $server || ! -x $agent ]]; then
  if [[ ! -f $repo_dir/web/dist/index.html ]]; then
    printf 'Build the embedded UI first: cd "%s" && make build-ui\n' "$repo_dir" >&2
    exit 1
  fi
  mkdir -p -- "$bin_dir"
  (
    cd -- "$repo_dir"
    # Ignore any cross-build target in the environment. SQLite needs cgo.
    GOOS=$(go env GOHOSTOS)
    GOARCH=$(go env GOHOSTARCH)
    export GOOS GOARCH
    CGO_ENABLED=1 go build -mod=readonly -o "$server" ./cmd/server
    CGO_ENABLED=0 go build -mod=readonly -o "$agent" ./cmd/agent
  )
fi

state_dir=${CHEETAH_MAC_STATE_DIR:-"$HOME/.local/share/cheetah-m4-pro"}
mkdir -p -- "$state_dir"
cd -- "$state_dir"

server_pid=
agent_pid=
cleanup() {
  trap '' INT TERM
  # Signal both before waiting for either. Go handles TERM for graceful shutdown.
  if [[ -n $agent_pid ]]; then kill -TERM "$agent_pid" 2>/dev/null || true; fi
  if [[ -n $server_pid ]]; then kill -TERM "$server_pid" 2>/dev/null || true; fi
  if [[ -n $agent_pid ]]; then wait "$agent_pid" || true; fi
  if [[ -n $server_pid ]]; then wait "$server_pid" || true; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

GOMEMLIMIT=2GiB "$server" &
server_pid=$!
GOMEMLIMIT=1GiB "$agent" &
agent_pid=$!

# macOS ships Bash 3.2 (no wait -n). Stop the pair when either child exits.
while kill -0 "$server_pid" 2>/dev/null && kill -0 "$agent_pid" 2>/dev/null; do
  sleep 1
done
printf 'A Cheetah process exited; stopping the native stack. See the output above.\n' >&2
exit 1
