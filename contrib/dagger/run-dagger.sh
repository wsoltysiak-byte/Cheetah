#!/usr/bin/env bash
set -eu

if [[ ${DAGGER_CLOUD_TOKEN+x} || ${DAGGER_CLOUD_URL+x} || ${DAGGER_CLOUD_ENGINE+x} ]]; then
  printf '%s\n' 'Ignoring Dagger Cloud environment settings; using a self-hosted engine.' >&2
fi
unset DAGGER_CLOUD_TOKEN DAGGER_CLOUD_URL DAGGER_CLOUD_ENGINE
export DO_NOT_TRACK=1 DAGGER_NO_UPDATE_CHECK=1

# The CLI also checks for saved credentials when no token is set.
if [[ -e ${XDG_CONFIG_HOME:-$HOME/.config}/dagger/credentials.json ]]; then
  printf '%s\n' 'Use a Dagger config directory without saved Cloud credentials.' >&2
  exit 1
fi

if [[ ${_EXPERIMENTAL_DAGGER_RUNNER_HOST:-} == dagger-cloud://* ]]; then
  printf '%s\n' 'Use a self-hosted Dagger runner, not a Cloud runner.' >&2
  exit 1
fi

if [[ ! ${_EXPERIMENTAL_DAGGER_RUNNER_HOST+x} && -S /run/dagger/buildkitd.sock ]]; then
  export _EXPERIMENTAL_DAGGER_RUNNER_HOST=unix:///run/dagger/buildkitd.sock
fi

exec dagger "$@"
