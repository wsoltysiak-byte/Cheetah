# Cheetah

<p align="center">
  <a href="https://github.com/wsoltysiak-byte/Cheetah/">
    <img alt="Cheetah" src="docs/static/img/logo.svg" width="220"/>
  </a>
</p>
<br/>
<p align="center">
  <a href="https://pkg.go.dev/github.com/wsoltysiak-byte/cheetah/v3" title="go reference">
    <img src="https://pkg.go.dev/badge/github.com/wsoltysiak-byte/cheetah/v3" alt="go reference">
  </a>
  <a href="https://github.com/wsoltysiak-byte/Cheetah/releases/latest" title="GitHub release">
    <img src="https://img.shields.io/github/v/release/wsoltysiak-byte/Cheetah?sort=semver" alt="GitHub release">
  </a>
  <a href="https://opensource.org/licenses/Apache-2.0" title="License: Apache-2.0">
    <img src="https://img.shields.io/badge/License-Apache%202.0-blue.svg" alt="License: Apache-2.0">
  </a>
</p>
<br/>

Cheetah is a simple, yet powerful CI/CD engine with great extensibility.

Cheetah is based on Woodpecker CI (https://github.com/woodpecker-ci/woodpecker).

![Cheetah](docs/cheetah.png)

## Installation & Resources

Cheetah can be installed in various ways (see the [installation instructions](docs/docs/30-administration/00-general.md) in this repository) and runs with SQLite as database by default.
It requires around 100 MB of RAM (Server) and 30 MB (Agent) at runtime in idle mode.

Configuration uses `CHEETAH_*` environment variables and `.cheetah.yml` or `.cheetah/` pipeline files. The previous `WOODPECKER_*` variables and `.woodpecker.yml` / `.woodpecker/` locations are still accepted when the Cheetah name is not set.

Container images are published as `ghcr.io/wsoltysiak-byte/cheetah-server`, `ghcr.io/wsoltysiak-byte/cheetah-agent`, and `ghcr.io/wsoltysiak-byte/cheetah-cli`.

## Documentation

Documentation lives in [`docs/`](docs/docs/10-intro/index.md) in this repository.

## Plugins

Cheetah can be extended via plugins. The plugin index in [`docs/plugins`](docs/plugins) lists plugins shipped with this repository and describes community plugins.

## License

Cheetah is Apache 2.0 licensed.
The source files have a header indicating which license they are under and what copyrights apply.

Everything in `docs/` is licensed under the Creative Commons Attribution-ShareAlike 4.0 International Public License.
