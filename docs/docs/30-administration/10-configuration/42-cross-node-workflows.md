# Run workflow DAGs across agent nodes

By default Cheetah runs each workflow on one agent. Cross-node scheduling lets independent steps in an explicit `depends_on` graph run on different Linux Docker agents. It does not require a particular agent for each branch; the queue uses the available matching agent slots.

## Configure shared storage and agents

Mount the same NFS, CephFS, or other shared filesystem at the same absolute path on each participating **Docker daemon host**. For remote Docker, mounting it only on the machine running the agent is not enough. The Docker daemon must be able to create run directories, and the step containers must have permission to read and write their contents.

Set these variables on the server:

```sh
CHEETAH_SPLIT_WORKFLOW_NODES=true
CHEETAH_SPLIT_WORKFLOW_SHARED_WORKSPACE=/mnt/ci/workflows
```

The defaults are `false` and no shared path. `WOODPECKER_SPLIT_WORKFLOW_NODES` and `WOODPECKER_SPLIT_WORKFLOW_SHARED_WORKSPACE` are also accepted. Add `split-workspace=true` to [the agent labels](./30-agent.md#agent_labels) only on Linux Docker agents that have this mount. Verify the mount before starting or advertising each agent; Docker can otherwise create a local directory at the same path. Eligible work waits in the queue if no labeled agent matches its other labels.

Cheetah bind-mounts a separate shared directory for each workflow run and matrix variant. Clone runs once per variant. Steps keep their usual `CI_WORKSPACE` path and pass files through it; branches that run in parallel should write to different paths. Only declared dependencies order readers after writers. Cheetah does not remove shared directories: restrict access to the mount and set retention that never deletes directories for queued or running work. To disable splitting, set the boolean to `false`; keep the labeled agents and mount available until already queued split work drains.

## Which workflows split

A workflow needs at least one resolved `depends_on` edge and at least two steps that can run independently. Sequential workflows, linear dependency chains and workflows with only empty dependency lists stay on one agent. Invalid step dependencies and cycles are reported as configuration errors.

Splitting is limited to repositories trusted to use volumes. Fork builds, sandbox-routed workflows and workflows targeting other backends stay node-local. Workflows using services, detached steps, step failure handlers or `failure: cancel`, or workflow concurrency limits also stay node-local. A workflow that another workflow needs to evaluate as a single failure outcome stays intact as well.

The first unit retains the workflow name; other units appear under that name with step suffixes. Each unit has its own agent, status and logs in the same pipeline. A failing unit prevents its dependent units from running, but does not stop an independent branch. Canceling the pipeline cancels its units together.
