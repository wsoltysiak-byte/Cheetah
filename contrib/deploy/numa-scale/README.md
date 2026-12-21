# Scale Cheetah across NUMA nodes

On a multi-socket Linux host, run one agent and one dedicated Docker daemon per NUMA node. Keeping the agent, daemon, workflow containers and workspace memory on the same node reduces cross-socket traffic. Separate Docker daemons also avoid sharing a single daemon's locks. Measure the effect on your workload before adopting this layout.

This example uses nodes 0 and 1 on a host with systemd, cgroup v2, rootful Docker Engine and `numactl`. It assumes a running Cheetah server. Use dedicated daemons for disposable CI jobs, not for services with persistent Docker volumes. Docker socket access is root-equivalent; do not expose these sockets to workflows or over TCP.

## Choose nodes and CPUs

```bash
lscpu -e=CPU,NODE,SOCKET,ONLINE
numactl --hardware
```

A socket can expose more than one NUMA node (for example, on an EPYC host with a different Nodes Per Socket setting). Use the actual node IDs and logical CPU lists, not socket IDs or assumed CPU numbering. Choose disjoint CPU lists local to each node and reserve CPU capacity for the server, database and host services. For nodes other than 0 and 1, add corresponding slice, mount, daemon config and agent env files; derive mount unit names with `systemd-escape --path --suffix=mount`.

The services use `numactl` for process CPU affinity and memory policy. The per-node slices also restrict CPUs and memory nodes for Docker's container scopes, which would not necessarily inherit the daemon process's affinity. The mount units use `mpol=bind:<node>` to constrain workspace pages to that node. The example's `size=8G` is a shared cap per node, not a reservation or a per-workflow limit. Adjust it for the node's available memory, accounting for concurrent workspaces, daemon/step memory and other services. A full tmpfs can fail workflows even if another node has free RAM.

## Install the host services

Run these commands from this directory for a new deployment. Install the agent binary as `/usr/local/bin/cheetah-agent` for the systemd option. Adapt executable paths in the units if your distribution packages `dockerd` or `numactl` differently.

```bash
sudo install -m 0644 -- ./*.service ./*.mount ./*.slice /etc/systemd/system/
sudo install -d -m 0755 /etc/cheetah
for node in 0 1; do
  sudo install -m 0644 "dockerd-numa${node}.json" /etc/cheetah/
  sudo install -m 0600 "agent-numa${node}.env.example" "/etc/cheetah/agent-numa${node}.env"
  sudo install -m 0600 /dev/null "/etc/cheetah/agent-numa${node}.secret"
done
sudoedit /etc/cheetah/dockerd-numa0.json /etc/cheetah/dockerd-numa1.json
sudoedit /etc/cheetah/agent-numa0.env /etc/cheetah/agent-numa1.env
sudoedit /etc/cheetah/agent-numa0.secret /etc/cheetah/agent-numa1.secret
```

Put the agent registration token in each secret file. Set the server's reachable **gRPC** address and TLS settings in the env files. Keep distinct agent names, registration state files and host health-check ports. Optional `numa=0` and `numa=1` labels let workflows request a specific node; omit the workflow's NUMA label to make it eligible for either agent.

Choose unused, disjoint bridge address pools in the JSON files. The default `docker0` bridge is disabled and each daemon creates workflow bridges from its own pool. The sample disables Docker's automatic firewall and masquerading setup so the daemons do not compete over host rules. It is suitable for preloaded, no-clone jobs with no published ports. For workflows needing external connectivity, configure routing, forwarding, NAT and filtering for the two pools outside Docker before enabling them. If you enable a default bridge, use a separate preconfigured bridge and subnet per daemon; setting `--bip` alone does not give each daemon a different bridge interface.

Set each slice's CPU list before starting either daemon. `set-property` without `--runtime` persists the setting across reboots. Use the same values later if running agents with Compose.

```bash
read -r -p 'Node 0 CPU list: ' NUMA0_CPUS
read -r -p 'Node 1 CPU list: ' NUMA1_CPUS
export NUMA0_CPUS NUMA1_CPUS
sudo systemctl daemon-reload
sudo systemctl start cheetahnuma0.slice cheetahnuma1.slice
sudo systemctl set-property cheetahnuma0.slice "AllowedCPUs=${NUMA0_CPUS:?}"
sudo systemctl set-property cheetahnuma1.slice "AllowedCPUs=${NUMA1_CPUS:?}"
sudo systemctl enable --now docker-cheetah@0.service docker-cheetah@1.service
```

Starting a daemon pulls in its tmpfs mount and layout service. The daemon has its own Unix socket, PID file, data and execution roots, and starts its own containerd. `BindPaths=` overlays only the dedicated daemon's `volumes` directory with the `volumes` subdirectory of that node's tmpfs, in the daemon's mount namespace. Ordinary Cheetah workflow volumes therefore land on tmpfs while images and other daemon state stay under `/var/lib/docker-numa0` or `/var/lib/docker-numa1`. Use fresh data roots: the bind mount hides any pre-existing local volumes there, and all local volume data and metadata in the tmpfs are lost on unmount or reboot. Do not share the roots with the host's ordinary Docker daemon or enable live restore on these daemons.

## Start the agents

Choose one method; do not start both sets of agents with the same identity and registration files.

### systemd

```bash
sudo systemctl enable --now cheetah-agent@0.service cheetah-agent@1.service
```

### Docker Compose

Run the [companion Compose file](./compose.yaml) on the host's **ordinary** rootful Docker daemon (with the `systemd` cgroup driver), after both workflow daemons are up. It runs just the agents, not the server or the workflow daemons. Each agent reaches its dedicated daemon through that daemon's socket and gets its own CPU set, slice and persistent state directory. The additional bind mount under `/run/cheetah-tmpfs` is for **agent temporary files**. Workflow workspaces are mounted by the target daemon, not by the agent container.

```bash
sudo install -d -m 0700 /var/lib/cheetah-agent-numa0 /var/lib/cheetah-agent-numa1
read -r -p 'Pinned ghcr.io/wsoltysiak-byte/cheetah-agent image: ' CHEETAH_AGENT_IMAGE
export CHEETAH_AGENT_IMAGE NUMA0_CPUS NUMA1_CPUS
sudo --preserve-env=CHEETAH_AGENT_IMAGE,NUMA0_CPUS,NUMA1_CPUS \
  docker --host=unix:///run/docker.sock compose -f compose.yaml up -d
```

Keep the same CPU and image settings on the next invocation. After a workflow daemon replaces its socket (for example, after a restart or reboot), rerun the Compose command with `--force-recreate` so the agents bind the new socket inodes. Drain and stop the agents before stopping either daemon or unmounting its tmpfs.

### Flag and environment reference

| CLI flag                                | Preferred environment variable                | Compatibility environment variables                                            |
| --------------------------------------- | --------------------------------------------- | ------------------------------------------------------------------------------ |
| `--backend-docker-host`                 | `CHEETAH_BACKEND_DOCKER_HOST`                 | `WOODPECKER_BACKEND_DOCKER_HOST`, `DOCKER_HOST`                                |
| `--max-workflows`                       | `CHEETAH_MAX_WORKFLOWS`                       | `WOODPECKER_MAX_WORKFLOWS`, `CHEETAH_MAX_PROCS`, `WOODPECKER_MAX_PROCS`        |
| `--labels` (legacy `--filter`)          | `CHEETAH_AGENT_LABELS`                        | `WOODPECKER_AGENT_LABELS`, `CHEETAH_FILTER_LABELS`, `WOODPECKER_FILTER_LABELS` |
| `--backend-docker-workspace-tmpfs`      | `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS`      | `WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS`                                    |
| `--backend-docker-workspace-tmpfs-size` | `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE` | `WOODPECKER_BACKEND_DOCKER_WORKSPACE_TMPFS_SIZE`                               |

There is no `CHEETAH_BACKEND_DOCKER_WORKSPACE_TMPFS_PATH`. Leave the per-workflow tmpfs flag off in this layout: it would create a separate tmpfs mount for each workflow instead of putting workspace pages under the shared node-bound cap. Tune the cap in the `.mount` files, not in the per-workflow size flag.

## Verify and measure

Check both sockets, slices and mounts before sending work. Inspect the volume backing mount from inside the daemon's mount namespace:

```bash
for node in 0 1; do
  sudo docker -H "unix:///run/docker-numa${node}.sock" info --format '{{.DockerRootDir}} {{.CgroupDriver}}'
  systemctl show "cheetahnuma${node}.slice" -p EffectiveCPUs -p EffectiveMemoryNodes
  findmnt --mountpoint "/mnt/cheetah/numa${node}" -o TARGET,FSTYPE,OPTIONS
  pid=$(systemctl show "docker-cheetah@${node}.service" -p MainPID --value)
  sudo nsenter --target "$pid" --mount -- findmnt --target "/var/lib/docker-numa${node}/volumes"
done
```

Check that both agents register. Run a workflow on each node; while its step runs, check that its process's `Cpus_allowed_list` and `Mems_allowed_list` in `/proc/<pid>/status` are within the assigned slice. On the corresponding socket, identify the step PID with `docker inspect`. Use the same socket to load the workflow image if the workload must run without external network access.

`CHEETAH_MAX_WORKFLOWS` is a per-agent limit. The examples start at 8 each (16 total); for a 64-slot comparison, start with 32 on each node if the workload fits. On asymmetric nodes, split slots by available CPU and memory instead. Raise the limits only after checking throughput and memory pressure on each node.

Follow [the Phase 6 results template](../../../bench/results/phase6-scale-template.md#p62--single-vs-multi-daemon-numa-scaling) for the single-daemon and multi-daemon arms at **1, 8, 32 and 64 offered workflows**. Record measured **completions/min** at each concurrency, not the concurrency as a throughput result. Match the Cheetah revision, workload, database, total CPU and memory allocation, slot ceiling, and workspace storage across both arms. If you use the deployment services instead of the template's transient units, document that and any differences in the two arms; do not attribute a disk-versus-tmpfs change to daemon scaling. Keep the raw reports and leave results pending until measured on the target host.

## Licence and dependencies

systemd, `numactl` and Docker are host OS or container runtime components under their own licences. This deployment adds no Go dependencies.
