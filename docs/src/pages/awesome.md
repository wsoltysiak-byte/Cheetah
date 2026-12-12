# Awesome Cheetah

A curated list of assets (tools, projects, blog posts) related to Cheetah CI.

If you want to add a new entry, open a [pull-request](https://github.com/wsoltysiak-byte/Cheetah/edit/main/docs/docs/92-awesome.md).

## Official Resources

- [Cheetah CI pipeline configs](https://github.com/wsoltysiak-byte/Cheetah/tree/main/.cheetah) - Complex setup containing different kind of pipelines
  - [Golang tests](https://github.com/wsoltysiak-byte/Cheetah/blob/main/.cheetah/test.yaml)
  - [Typescript, eslint & Vue](https://github.com/wsoltysiak-byte/Cheetah/blob/main/.cheetah/web.yaml)
  - [Docusaurus & publishing to GitHub Pages](https://github.com/wsoltysiak-byte/Cheetah/blob/main/.cheetah/docs.yaml)
  - [Docker container building](https://github.com/wsoltysiak-byte/Cheetah/blob/main/.cheetah/docker.yaml)

## Projects using Cheetah

- [Cheetah CI](https://github.com/wsoltysiak-byte/Cheetah/tree/main/.cheetah) itself
- [All official plugins](https://codeberg.org/cheetah-plugins)
- [dessalines/thumb-key](https://github.com/dessalines/thumb-key/blob/main/.cheetah.yml) - Android Jetpack compose linting and building
- [Vieter](https://git.rustybever.be/vieter-v/vieter) - Archlinux/Pacman repository server & automated package build system
  - [Rieter](https://git.rustybever.be/Chewing_Bever/rieter) - Rewrite of the Vieter project in Rust
- [Alex](https://git.rustybever.be/Chewing_Bever/alex) - Minecraft server wrapper designed to automate backups & complement Docker installations
- [OpenCloud](https://github.com/opencloud-eu/opencloud) - An open source platform for secure file management, sharing and collaboration, with team spaces and flexible self-hosting

## Tools

- [Convert Drone CI pipelines to Cheetah CI](https://codeberg.org/lafriks/cheetah-pipeline-transform)
- [Ansible NAS](https://github.com/davestephens/ansible-nas/) - a homelab Ansible playbook that can set up Cheetah CI and Gitea
- [MASH](https://github.com/mother-of-all-self-hosting/mash-playbook) - an Ansible playbook that can [set up Cheetah CI](https://github.com/mother-of-all-self-hosting/mash-playbook/blob/main/components/cheetah_ci_server/README.md) alongside 250+ other self-hosted services, including Forgejo and Gitea
- [picus](https://github.com/windsource/picus) - Picus connects to a Cheetah CI server and creates an agent in the cloud when there are pending workflows.
- [Hetzner cloud](https://www.hetzner.com/cloud) based [Cheetah compatible autoscaler](https://git.ljoonal.xyz/ljoonal/hetzner-ci-autoscaler) - Creates and destroys VPS instances based on the count of pending & running jobs.
- [cheetah-lint](https://git.schmidl.dev/schtobia/cheetah-lint) - A repository for linting a Cheetah config file via pre-commit hook
- [cheetah-shellcheck](https://forge.colobox.com/rfinnie/cheetah-shellcheck) - A pre-commit hook which runs workflow steps' commands through [shellcheck](https://www.shellcheck.net/) lint.
- [Grafana Dashboard](https://github.com/Janik-Haag/cheetah-grafana-dashboard) - A dashboard visualizing information exposed by the Cheetah prometheus endpoint.
- [cheetah-autoscaler](https://github.com/Lerentis/cheetah-autoscaler) - Yet another Cheetah autoscaler currently targeting [Hetzner cloud](https://www.hetzner.com/cloud) that works in parallel to other autoscaler implementations.
- [Cheetah MCP](https://github.com/j04n-f/cheetah-mcp) - A Model Context Protocol (MCP) server that connects AI assistants to Cheetah CI. Debug pipeline failures, analyze build logs, and troubleshoot CI/CD configurations with AI assistance.
- [Pipeline Inbox for Forgejo and Gitea](https://plugins.jetbrains.com/plugin/35556-pipeline-inbox-for-forgejo-and-gitea) - A JetBrains IDE plugin; for Codeberg repositories built by Cheetah CI (ci.codeberg.org or your own Cheetah server), it lists their pipelines (beta), with steps and logs, instead of Forgejo Actions runs. Listing is free; cancel and re-run are paid.
- [eslint-plugin-cheetah](https://codeberg.org/adamlui/eslint-plugin-cheetah/#readme) - ESLint rules for Cheetah CI files. Includes 400+ [ShellCheck](https://www.shellcheck.net/wiki/) rules (in `strict` config).

## [Configuration Extensions](/docs/usage/extensions#configuration)

- [Dynamic Pipelines for Nix Flakes](https://github.com/pinpox/cheetah-flake-pipeliner) - Define pipelines as Nix Flake outputs
- [Starlark Config Extension](https://github.com/opencloud-eu/cheetah-ci-config-service) - Drone's starlark suport as service

## Pipelines

- [Collection of pipeline examples](https://codeberg.org/Codeberg-CI/examples)

## Posts & tutorials

- [Step-by-step guide to modern, secure and Open-source CI setup](https://devforth.io/blog/step-by-step-guide-to-modern-secure-ci-setup/)
- [Using Cheetah CI for my static sites](https://jan.wildeboer.net/2022/07/Cheetah-CI-Jekyll/)
- [Cheetah CI @ Codeberg](https://www.sarkasti.eu/articles/post/cheetah/)
- [Deploy Docker/Compose using Cheetah CI](https://hinty.io/vverenko/deploy-docker-compose-using-cheetah-ci/)
- [Installing Cheetah CI in your personal homelab](https://pwa.io/articles/installing-cheetah-in-your-homelab/)
- [Locally Cached Nix CI with Cheetah](https://blog.kotatsu.dev/posts/2023-04-21-cheetah-nix-caching/)
- [How to run Cypress auto-tests on Cheetah CI and report results to Slack](https://devforth.io/blog/how-to-run-cypress-auto-tests-on-cheetah-ci-and-report-results-to-slack/)
- [Quest For CICD - CheetahCI](https://omaramin.me/posts/cheetah/)
- [Installing gitea and cheetah using binary packages](https://neelex.com/2023/03/26/Installing-gitea-using-binary-packages/)
- [Deploying mdbook to codeberg pages using Cheetah CI](https://www.markpitblado.me/blog/deploying-mdbook-to-codeberg-pages-using-cheetah-ci/)
- [Deploy a Fly app with Cheetah CI](https://joeroe.io/2024/01/09/deploy-fly-cheetah-ci.html)
- [Ansible - using Cheetah as an alternative to Semaphore](https://pat-s.me/ansible-using-cheetah-as-an-alternative-to-semaphore/)
- [Simple selfhosted CI/CD with Cheetah](https://xyquadrat.ch/blog/simple-ci-with-cheetah/)
- [Notes to self on Cheetah-CI](https://jpmens.net/2023/09/22/notes-to-self-on-cheetah-ci/)
- [CI/CD with Cheetah and Gitea](https://wilw.dev/blog/2023/04/23/cheetah-ci/)
- [Dookerized deploy setup using Cheetah CI and Harbor registry](https://devforth.io/blog/dookerized-deploy-setup-using-cheetah-ci-and-harbor-registry/)
- [Cheetah Shenanigans](https://jan.wildeboer.net/2024/12/Cheetah-Shenanigans/)
- [Ansible - using Cheetah as an alternative to Semaphore](https://pat-s.me/ansible-using-cheetah-as-an-alternative-to-semaphore/)
- [Building a blog using Hugo, MinIO, and Cheetah CI](https://bluemedia.dev/blog/blog-using-hugo-minio-and-woodpcker-ci/)
- [Cheetah CI](https://blog.mariom.pl/posts/2023/03/cheetah/)
- [Deploy Gitea and Cheetah CI with Docker Compose](https://www.alexruf.net/posts/deploy-gitea-cheetah-docker-compose/)
- [Improving Multi-Arch Image Build Performance by not Emulating](https://blog.mei-home.net/posts/improving-container-image-build-perf-with-buildah/)
- [CI pipelines with Cheetah](https://blog.reinhard.codes/2024/11/19/ci-pipelines-with-cheetah/)
- [Setting up Cheetah CI at home](https://jamesbrechtel.com/posts/wasting-time-for-misery-and-loss/)
- [Cheetah CI with automatic runner creation](https://jbb.ghsq.de/2023/05/14/self-hosted-ci-hetzner.html)
- [Self-Hosted CI: Install and Run Cheetah CI on Your VPS](https://mangohost.net/blog/self-hosted-ci-install-and-run-cheetah-ci-on-your-vps/)
- [Automating My Blog With Gitea and Cheetah](https://bgenc.net/2022.11.19.automating-my-blog-with-gitea-and-cheetah/)
- [Testcontainers in Cheetah CI](https://gaborpihaj.com/posts/testcontainers-in-cheetah-ci/)

## Videos

- [Replace Ansible Semaphore with Cheetah CI](https://www.youtube.com/watch?v=d610YPvCB0E)
- ["unexpected EOF" error when trying to pair Cheetah CI served through the Caddy with Gitea](https://www.youtube.com/watch?v=n7Hyvt71Np0)
- [CICD Environment in Docker Swarm behind Caddy Server - Part 2 Cheetahci](https://www.youtube.com/watch?v=rkbw_k7JvS0)
- [How to Build & Publish Custom Docker Container using Gitea & Cheetah behind Caddy Server | TUNEIT](https://www.youtube.com/watch?v=9m7DbgL1mNk)
- [Radicle Cheetah CI Integration](https://www.youtube.com/watch?v=Ks1nbYLn4P8)
- [cheetah-ci/cheetah - Gource visualisation](https://www.youtube.com/watch?v=38JuakZ6m5s)
- [Cheetah CI](https://www.youtube.com/watch?v=Htd98Mepu4s)

## Plugins

We have a separate [index](/plugins) for plugins.

## Useful images

- [GodotCI](https://codeberg.org/Bigaston/GodotCI) - Images for Cheetah to automate build of Godot games
