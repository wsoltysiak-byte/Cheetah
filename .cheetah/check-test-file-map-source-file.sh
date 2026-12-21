#!/bin/bash
shopt -s globstar
shopt -s nullglob

r=0
for f in **/*_test.go; do
  case "$f" in
    *fuzz_test.go|*_utils_test.go|e2e/*) continue ;;
    # Exercise the real HTTP API, datastore, scheduler, and agent together.
    bench/local/e2e_test.go) continue ;;
    # Cover cache configuration, keys, access policy, and eviction together.
    pipeline/backend/common/cache/cache_test.go) continue ;;
    # Cover backend options and their effects across the workflow lifecycle.
    pipeline/backend/docker/cache_linux_test.go|pipeline/backend/docker/workspace_test.go|\
    pipeline/backend/kubernetes/cache_test.go|pipeline/backend/kubernetes/workspace_test.go) continue ;;
    # Check timing across workflow setup and step execution.
    pipeline/runtime/timing_test.go) continue ;;
    # Cover creation, queueing, and ordering of forge status reports.
    server/pipeline/forge_status_test.go) continue ;;
    # Check compiled workflow splitting through task planning and dispatch.
    server/pipeline/queue_split_test.go) continue ;;
    # Exercise token management, authorization, and rate limits through HTTP.
    server/router/scoped_agent_test.go) continue ;;
  esac
  base=${f%_test.go}
  [[ -f $base.go || -f ${base%_bench}.go || -f ${base%_linux}.go ]] && continue
  echo "$f"; r=1
done
exit $r
