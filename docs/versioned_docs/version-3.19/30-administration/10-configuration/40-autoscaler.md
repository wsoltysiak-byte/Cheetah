# Autoscaler

If your would like dynamically scale your agents with the load, you can use [our autoscaler](https://github.com/wsoltysiak-byte/Cheetah).

Please note that the autoscaler is not feature-complete yet. You can follow the progress [here](https://github.com/wsoltysiak-byte/Cheetah).

## Setup

### docker compose

If you are using docker compose you can add the following to your `docker-compose.yaml` file:

```yaml
services:
  cheetah-server:
    image: ghcr.io/wsoltysiak-byte/cheetah-server:next
    [...]

  cheetah-autoscaler:
    image: woodpeckerci/autoscaler:next
    restart: always
    depends_on:
      - cheetah-server
    environment:
      - CHEETAH_SERVER=https://your-cheetah-server.tld # the url of your cheetah server / could also be a public url
      - CHEETAH_TOKEN=${CHEETAH_TOKEN} # the api token you can get from the UI https://your-cheetah-server.tld/user
      - CHEETAH_MIN_AGENTS=0
      - CHEETAH_MAX_AGENTS=3
      - CHEETAH_WORKFLOWS_PER_AGENT=2 # the number of workflows each agent can run at the same time
      - CHEETAH_GRPC_ADDR=grpc.your-cheetah-server.tld # the grpc address of your cheetah server, publicly accessible from the agents. See https://github.com/wsoltysiak-byte/Cheetah for an example of how to expose it. Do not include "https://" in the value.
      - CHEETAH_GRPC_SECURE=true
      - CHEETAH_AGENT_ENV= # optional environment variables to pass to the agents
      - CHEETAH_PROVIDER=hetznercloud # set the provider, you can find all the available ones down below
      - CHEETAH_HETZNERCLOUD_API_TOKEN=${CHEETAH_HETZNERCLOUD_API_TOKEN} # your api token for the Hetzner cloud
```
