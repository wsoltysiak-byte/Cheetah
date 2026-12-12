# Docker Compose

This example [docker-compose](https://docs.docker.com/compose/) setup shows the deployment of a Cheetah instance connected to GitHub (`CHEETAH_GITHUB=true`). If you are using another forge, please change this including the respective secret settings.

Before starting, you will need to register an OAuth App with your forge — see the [forge documentation](https://github.com/wsoltysiak-byte/Cheetah) for instructions.

It creates persistent volumes for the server and agent config directories. The bundled SQLite DB is stored in `/var/lib/cheetah` and is the most important part to be persisted as it holds all users and repository information.

The server uses the default port `8000` and gets exposed to the host here, so CheetahWO can be accessed through this port on the host or by a reverse proxy sitting in front of it.

```yaml title="docker-compose.yaml"
services:
  cheetah-server:
    image: ghcr.io/wsoltysiak-byte/cheetah-server:v3
    ports:
      - 8000:8000
    volumes:
      - cheetah-server-data:/var/lib/cheetah/
    environment:
      - CHEETAH_OPEN=true
      - CHEETAH_HOST=${CHEETAH_HOST}
      - CHEETAH_GITHUB=true
      - CHEETAH_GITHUB_CLIENT=${CHEETAH_GITHUB_CLIENT}
      - CHEETAH_GITHUB_SECRET=${CHEETAH_GITHUB_SECRET}
      - CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}

  cheetah-agent:
    image: ghcr.io/wsoltysiak-byte/cheetah-agent:v3
    command: agent
    restart: always
    depends_on:
      - cheetah-server
    volumes:
      - cheetah-agent-config:/etc/cheetah
      - /var/run/docker.sock:/var/run/docker.sock
    environment:
      - CHEETAH_SERVER=cheetah-server:9000
      - CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}

volumes:
  cheetah-server-data:
  cheetah-agent-config:
```

Cheetah must know its own address. You must therefore specify the public address in the format `<scheme>://<hostname>`. Please omit any trailing slashes:

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     environment:
       - [...]
+      - CHEETAH_HOST=${CHEETAH_HOST}
```

It is also possible to customize the ports used. Cheetah uses a separate port for gRPC and for HTTP. The agent makes gRPC calls and connects to the gRPC port. They can be configured with `*_ADDR` variables:

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     environment:
       - [...]
+      - CHEETAH_GRPC_ADDR=${CHEETAH_GRPC_ADDR}
+      - CHEETAH_SERVER_ADDR=${CHEETAH_HTTP_ADDR}
```

If the agents establish a connection via the Internet, TLS encryption should be activated for gRPC. The agent must then be configured properly:

```diff title="docker-compose.yaml"
 services:
   cheetah-agent:
     [...]
     environment:
       - [...]
+      - CHEETAH_GRPC_SECURE=true # defaults to false
+      - CHEETAH_GRPC_SKIP_VERIFY=false # default
```

As agents execute pipeline steps as Docker containers, they require access to the Docker daemon of the host machine:

```diff title="docker-compose.yaml"
 services:
   [...]
   cheetah-agent:
     [...]
+    volumes:
+      - /var/run/docker.sock:/var/run/docker.sock
```

Agents require the server address for communication between agents and servers. The agent connects to the gRPC port of the server:

```diff title="docker-compose.yaml"
 services:
   cheetah-agent:
     [...]
     environment:
+      - CHEETAH_SERVER=cheetah-server:9000
```

The server and the agents use a shared secret to authenticate the communication. This should be a random string, which you should keep secret. You can create such a string with `openssl rand -hex 32`:

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     environment:
       - [...]
+      - CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}
   cheetah-agent:
     [...]
     environment:
       - [...]
+      - CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}
```

## Handling sensitive data

There are several options for handling sensitive data in `docker compose` or `docker swarm` configurations:

For Docker Compose, you can use an `.env` file next to your compose configuration to store the secrets outside the compose file. Although this separates the configuration from the secrets, it is still not very secure.

Alternatively, you can also use `docker-secrets`. As it can be difficult to use `docker-secrets` for environment variables, Cheetah allows reading sensitive data from files by providing a `*_FILE` option for all sensitive configuration variables. Cheetah will then attempt to read the value directly from this file. Note that the original environment variable will overwrite the value read from the file if it is specified at the same time.

```diff title="docker-compose.yaml"
 services:
   cheetah-server:
     [...]
     environment:
       - [...]
+      - CHEETAH_AGENT_SECRET_FILE=/run/secrets/cheetah-agent-secret
+    secrets:
+      - cheetah-agent-secret
+
+ secrets:
+   cheetah-agent-secret:
+     external: true
```

To store values in a docker secret you can use the following command:

```bash
echo "my_agent_secret_key" | docker secret create cheetah-agent-secret -
```

## SELinux Considerations

If you're running Cheetah on a system with SELinux enabled (RHEL, CentOS, Fedora, etc.), you may need to add the `:z` or `:Z` option to volume mounts. For the Docker socket volume:

```yaml
volumes:
  - /var/run/docker.sock:/var/run/docker.sock:z
```

For more details and other SELinux-related solutions, see the [Troubleshooting](../../20-usage/100-troubleshooting.md#selinux-issues) page.
