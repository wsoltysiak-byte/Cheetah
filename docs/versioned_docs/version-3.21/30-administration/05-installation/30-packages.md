# Distribution packages

:::tip
For a full list of operating systems and architectures that Cheetah is built for, including which components are available on each, see [Supported platforms](./05-supported-platforms.md).
:::

## Official packages

- DEB
- RPM

DEB and RPM packages are built for `linux/amd64` and `linux/arm64`. For other architectures, use the binary tarballs or container images linked from the [Supported platforms](./05-supported-platforms.md) page.

The pre-built packages are available on the [GitHub releases](https://github.com/wsoltysiak-byte/Cheetah/releases/latest) page. The packages can be installed using the package manager of your distribution.

```Shell
RELEASE_VERSION=$(curl -s https://api.github.com/repos/cheetah-ci/cheetah/releases/latest | grep -Po '"tag_name":\s"v\K[^"]+')

# Debian/Ubuntu (x86_64)
curl -fLOOO "https://github.com/wsoltysiak-byte/Cheetah/releases/download/v${RELEASE_VERSION}/cheetah-{server,agent,cli}_${RELEASE_VERSION}_amd64.deb"
sudo apt --fix-broken install ./cheetah-{server,agent,cli}_${RELEASE_VERSION}_amd64.deb

# CentOS/RHEL (x86_64)
sudo dnf install https://github.com/wsoltysiak-byte/Cheetah/releases/download/v${RELEASE_VERSION}/cheetah-{server,agent,cli}-${RELEASE_VERSION}-1.x86_64.rpm
```

The package installation will create a systemd service file for the Cheetah server and agent along with an example environment file. To configure the server, copy the example environment file `/etc/cheetah/cheetah-server.env.example` to `/etc/cheetah/cheetah-server.env` and adjust the values.

```ini title="/usr/local/lib/systemd/system/cheetah-server.service"
[Unit]
Description=CheetahCI server
Documentation=https://github.com/wsoltysiak-byte/Cheetah
Requires=network.target
After=network.target
ConditionFileNotEmpty=/etc/cheetah/cheetah-server.env
ConditionPathExists=/etc/cheetah/cheetah-server.env

[Service]
Type=simple
EnvironmentFile=/etc/cheetah/cheetah-server.env
User=cheetah
Group=cheetah
ExecStart=/usr/local/bin/cheetah-server
WorkingDirectory=/var/lib/cheetah/
StateDirectory=cheetah

[Install]
WantedBy=multi-user.target
```

```shell title="/etc/cheetah/cheetah-server.env"
CHEETAH_OPEN=true
CHEETAH_HOST=${CHEETAH_HOST}
CHEETAH_GITHUB=true
CHEETAH_GITHUB_CLIENT=${CHEETAH_GITHUB_CLIENT}
CHEETAH_GITHUB_SECRET=${CHEETAH_GITHUB_SECRET}
CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}
```

After installing the agent, copy the example environment file `/etc/cheetah/cheetah-agent.env.example` to `/etc/cheetah/cheetah-agent.env` and adjust the values as well. The agent will automatically register itself with the server.

```ini title="/usr/local/lib/systemd/system/cheetah-agent.service"
[Unit]
Description=CheetahCI agent
Documentation=https://github.com/wsoltysiak-byte/Cheetah
Requires=network.target
After=network.target
ConditionFileNotEmpty=/etc/cheetah/cheetah-agent.env
ConditionPathExists=/etc/cheetah/cheetah-agent.env

[Service]
Type=simple
EnvironmentFile=/etc/cheetah/cheetah-agent.env
User=cheetah
Group=cheetah
ExecStart=/usr/local/bin/cheetah-agent
WorkingDirectory=/var/lib/cheetah/
StateDirectory=cheetah

[Install]
WantedBy=multi-user.target
```

```shell title="/etc/cheetah/cheetah-agent.env"
CHEETAH_SERVER=localhost:9000
CHEETAH_AGENT_SECRET=${CHEETAH_AGENT_SECRET}
```

## Manual installation from Linux binaries

1. Download the Cheetah server and agent tarballs for your Linux architecture from the [GitHub releases](https://github.com/wsoltysiak-byte/Cheetah/releases/latest) page.

2. Extract both tarballs and install the `cheetah-server` and `cheetah-agent` binaries in `/usr/local/bin/`. This example uses Linux ARM64; choose tarballs matching your architecture. Run these commands from the directory containing the downloaded tarballs.

   ```shell
   tar -xzf cheetah-server_linux_arm64.tar.gz
   tar -xzf cheetah-agent_linux_arm64.tar.gz
   sudo install -m 755 cheetah-server cheetah-agent /usr/local/bin/
   ```

3. Create the `/etc/cheetah` directory and the server and agent environment files using the examples above. Replace the `${...}` placeholders with values for your installation, including the public `CHEETAH_HOST` URL. Set the same `CHEETAH_AGENT_SECRET` value in both files.

   ```shell
   sudo mkdir -p /etc/cheetah
   sudoedit /etc/cheetah/cheetah-server.env
   sudoedit /etc/cheetah/cheetah-agent.env
   ```

4. Create the `cheetah` system user and its working directory.

   ```shell
   sudo useradd --system --user-group --home-dir /var/lib/cheetah --create-home --shell /usr/sbin/nologin cheetah
   ```

   Save the server and agent systemd unit examples above as `/etc/systemd/system/cheetah-server.service` and `/etc/systemd/system/cheetah-agent.service`. Then load and start the services:

   ```shell
   sudo systemctl daemon-reload
   sudo systemctl enable --now cheetah-server cheetah-agent
   ```

5. Check that both services are running:

   ```shell
   systemctl status cheetah-server cheetah-agent
   ```

   Check the agent logs for connection errors, then confirm that the agent appears in the Cheetah server's agent list:

   ```shell
   journalctl -u cheetah-agent -b
   ```

## Community packages

:::info
Cheetah itself is not responsible for creating these packages. Please reach out to the people responsible for packaging Cheetah for the individual distributions.
:::

- [Alpine (Edge)](https://pkgs.alpinelinux.org/packages?name=cheetah&branch=edge&repo=&arch=&maintainer=)
- [Arch Linux](https://archlinux.org/packages/?q=cheetah)
- [openSUSE](https://software.opensuse.org/package/cheetah)
- [YunoHost](https://apps.yunohost.org/app/cheetah)
- [Cloudron](https://www.cloudron.io/store/org.cheetah_ci.cloudronapp.html)
- [Easypanel](https://easypanel.io/docs/templates/cheetahci)
- [Homebrew](https://formulae.brew.sh/formula/cheetah-cli) (CLI only)

### NixOS

:::info
This module is not maintained by the Cheetah developers.
If you experience issues please open a bug report in the [nixpkgs repo](https://github.com/NixOS/nixpkgs/issues/new/choose) where the module is maintained.
:::

In theory, the NixOS installation is very similar to the binary installation and supports multiple backends.
In practice, the settings are specified declaratively in the NixOS configuration and no manual steps need to be taken.

<!-- cspell:words Optimisation -->

```nix
{ config
, ...
}:
let
  domain = "cheetah.example.org";
in
{
  # This automatically sets up certificates via let's encrypt
  security.acme.defaults.email = "acme@example.com";
  security.acme.acceptTerms = true;

  # Setting up a nginx proxy that handles tls for us
  services.nginx = {
    enable = true;
    openFirewall = true;
    recommendedTlsSettings = true;
    recommendedOptimisation = true;
    recommendedProxySettings = true;
    virtualHosts."${domain}" = {
      enableACME = true;
      forceSSL = true;
      locations."/".proxyPass = "http://localhost:3007";
    };
  };

  services.cheetah-server = {
    enable = true;
    environment = {
      CHEETAH_HOST = "https://${domain}";
      CHEETAH_SERVER_ADDR = ":3007";
      CHEETAH_OPEN = "true";
    };
    # You can pass a file with env vars to the system it could look like:
    # CHEETAH_AGENT_SECRET=XXXXXXXXXXXXXXXXXXXXXX
    environmentFile = "/path/to/my/secrets/file";
  };

  # This sets up a cheetah agent
  services.cheetah-agents.agents."docker" = {
    enable = true;
    # We need this to talk to the podman socket
    extraGroups = [ "podman" ];
    environment = {
      CHEETAH_SERVER = "localhost:9000";
      CHEETAH_MAX_WORKFLOWS = "4";
      DOCKER_HOST = "unix:///run/podman/podman.sock";
      CHEETAH_BACKEND = "docker";
    };
    # Same as with cheetah-server
    environmentFile = [ "/var/lib/secrets/cheetah.env" ];
  };

  # Here we setup podman and enable dns
  virtualisation.podman = {
    enable = true;
    defaultNetwork.settings = {
      dns_enabled = true;
    };
  };
  # This is needed for podman to be able to talk over dns
  networking.firewall.interfaces."podman0" = {
    allowedUDPPorts = [ 53 ];
    allowedTCPPorts = [ 53 ];
  };
}
```

All configuration options can be found via [NixOS Search](https://search.nixos.org/options?channel=unstable&size=200&sort=relevance&query=cheetah). There are also some additional resources on how to utilize Cheetah more effectively with NixOS on the [Awesome Cheetah](/awesome) page, like using the runners nix-store in the pipeline.
