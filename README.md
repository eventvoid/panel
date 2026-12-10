<p align="center">
  <img src="docs/logo.png" alt="" width="64" height="64">
</p>
<h1 align="center">modularnost</h1>
<p align="center">A web panel for deploying and operating Docker Swarm stacks.</p>
<p align="center">
  <a href="#installation">Install</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#modules">Modules</a>
</p>

[![Expanded storefront stack with its services, images, and running replicas](docs/screenshots/stacks-dark.webp)](docs/screenshots/stacks-dark.webp#gh-dark-mode-only)
[![Expanded storefront stack with its services, images, and running replicas](docs/screenshots/stacks.webp)](docs/screenshots/stacks.webp#gh-light-mode-only)

## What it does

- **Overview** — workloads grouped by stack, services below their replica targets, node resource usage, and recent deployments. Successfully completed one-shot services are marked **Completed**. See [Navigation](docs/operations.md#navigation) for the sidebar and service pages.
- Browse live Swarm stacks and services, inspect replicas, images and digests, stream logs by replica, and edit Traefik routing labels through a form.
- Deploy saved Compose files, redeploy services from the registry, trigger updates from CI, and review deploy history and the [audit log](docs/operations.md#audit-log). See the [operations guide](docs/operations.md).
- Manage [networks](docs/operations.md#networks), [nodes](docs/operations.md#nodes), and [Swarm secrets, configs and local volumes](docs/swarm-resources.md).
- See current CPU and memory for replicas across the cluster or on a service page. Use Grafana or a module for metrics history and alerts. See the [resource sizing guide](docs/resource-tuning.md).

## Installation

- [New server](#new-server): install Docker, Swarm and Traefik with the panel.
- [Existing Swarm](#existing-swarm): deploy the panel as a separate stack and
  use your existing reverse proxy.

### New server

One command on a fresh Ubuntu/Debian host with a domain pointed at it. It
installs Docker from Docker's signed APT repository, initialises a one-node
swarm, and brings up Traefik with a
Let's Encrypt certificate and the panel behind it:

```sh
curl -fsSL https://raw.githubusercontent.com/modularnost/panel/main/scripts/install.sh | sh
```

It asks for the domain and for an email for Let's Encrypt. For an internal network Let's Encrypt cannot reach, an empty email skips TLS and the installer warns that HTTP traffic is unencrypted. The admin password is printed once at the end.

Run it as root.

Set the variables instead and it asks nothing, which is what an unattended run
needs:

```sh
curl -fsSL https://raw.githubusercontent.com/modularnost/panel/main/scripts/install.sh |
  DOMAIN=panel.example.com EMAIL=you@example.com sh
```

Re-running it reuses the Swarm, network and stack. The generated Compose file
and keys live in `/etc/modularnost`.

| Variable | Default | |
| --- | --- | --- |
| `DOMAIN` | asked | |
| `EMAIL` | asked | Let's Encrypt account; empty means plain HTTP |
| `PANEL_VERSION` | `latest` | image tag, see the table below |
| `PANEL_IMAGE` | `ghcr.io/modularnost/panel:$PANEL_VERSION` | your own build |
| `TRAEFIK_IMAGE` | `traefik:v3.8.0@sha256:00c9734983e74ae35a1fc18eaee9e9da13f3dde95c4e45b3b8c3b60e0dbd2d17` | Traefik image |
| `PANEL_STACK` | `panel` | stack name |
| `PANEL_INSTALL_MODE` | `standalone` | `existing-swarm` deploys to a running Swarm |
| `PANEL_PORT` | `8080` | published HTTP port in `existing-swarm` mode |
| `PANEL_CONFIG` | `/etc/modularnost` | directory for generated Compose and keys |
| `PANEL_NETWORK` | `modularnost` | overlay network name in `standalone` mode |
| `PANEL_INSTALL_LOG` | `/var/log/modularnost-install.log` | installer log path |
| `PANEL_ADMIN_PASSWORD` | generated | initial admin password |
| `ADVERTISE_ADDR` | detected | swarm address, if the host has several |
| `FIREWALL` | `on` | `off` leaves the host's firewall as it was, see [Ports](#ports) |
| `FIREWALL_ALLOW` | | more ports to keep reachable, `10050/tcp,53/udp`; read on the first install only, later use the Ports page |

### Ports

The installer closes the host: from the internet only SSH, 80 and 443 answer,
and the swarm's own ports (2377, 7946, 4789 and ESP) answer only to the nodes of
the cluster. A small service on every node, `firewall`, keeps one iptables chain
of its own, `MODULARNOST`, in step with the panel; it holds `NET_ADMIN` and the
host's network and nothing else, and listens on nothing.

The **Nodes** page shows **IPv6 rules not applied** and the error when a node applies its IPv4 rules but fails to apply IPv6 rules.

| Port | Open to | |
| --- | --- | --- |
| SSH (the ports `sshd` listens on, and 22) | everyone | never closed by this |
| 80, 443 | everyone | Traefik and the certificate challenge |
| 2377, 7946, 4789, ESP | the nodes of the cluster and servers allowed on the Nodes page | the swarm |
| what listened here before the install | everyone, as before | listed at the end of the install; copied to the Ports page once |
| a port opened on the **Ports** page | everyone | on every node |
| anything else, published ports included | nobody | |

What was there before stays reachable, so that an install does not break what a
server already did; the list is written down at the first install and then lives
on the Ports page, where it can be changed. `FIREWALL_ALLOW` adds to it.

**A port a service publishes is closed too.** Docker redirects it before the
host's firewall sees the packet, so a second chain, `MODULARNOST-FWD`, sits in
`DOCKER-USER` and drops what Docker redirected unless the port is open. A service
that publishes 5432 is therefore unreachable from outside until an admin opens
5432 on **Ports**, which lists every published port and whether it is open.
Containers reach each other and the outside as before. Prefer routing HTTP
through Traefik over publishing a port.

See [Nodes](docs/operations.md#nodes) to allow a server through the firewall and join it to the Swarm. Between servers of different providers, use a private network or WireGuard (`ADVERTISE_ADDR`). The overlay network is created encrypted, which costs nothing on one node. Encryption needs the kernel's IPsec (`esp4`). If the kernel image disables it, the installer reports that it created a plain network. Traffic between servers is then unencrypted, so use a private network or WireGuard there.

The rules live in the kernel: a stopped service leaves them in place, a reboot clears them until the service is back (some seconds), and `uninstall.sh` removes the chains on the node it runs on.

To remove it again — the swarm and other stacks are left alone:

```sh
sudo sh scripts/uninstall.sh
sudo sh scripts/uninstall.sh --purge
```

By default, uninstall keeps the database, any certificates, the configuration directory and the panel network. With `--purge`, it deletes the database, any certificates and the configuration directory (including the key for saved registry credentials), and removes the panel network.

### Existing Swarm

The Docker SDK requires Engine API 1.40 or later on managers and agents.

For direct HTTP access over a trusted LAN or VPN, run on a manager as root:

```sh
curl -fsSL https://raw.githubusercontent.com/modularnost/panel/main/scripts/install.sh |
  PANEL_INSTALL_MODE=existing-swarm sh
```

The installer prints the address and initial password. It pins SQLite to
this manager and publishes port `8080` on this node. Set `PANEL_PORT` to
choose another port. The installer leaves existing stacks and firewall
settings alone. Limit access to your LAN or VPN.

Re-run the same command on the same manager to update. Use the original
`PANEL_STACK`, `PANEL_CONFIG` and `PANEL_PORT` if you set them. If the stack
name or configuration directory is occupied, choose a free one before the
first install. To remove the stack and keep its data, run
`docker stack rm <stack-name>`.

#### Manual deployment or an existing reverse proxy

Deploy [stack.yml](stack.yml) as a new stack from a manager or through Portainer. Set `PANEL_ADMIN_PASSWORD` and a shared `PANEL_MODULE_SECRET`. See [Metrics across nodes](docs/operations.md#metrics-across-nodes) to give agents dedicated keys. Run the following from a manager.

```sh
export PANEL_ADMIN_PASSWORD PANEL_MODULE_SECRET
docker stack deploy -c stack.yml panel
```

If you use an existing Traefik, remove the panel's `8080:8080` port mapping, attach the panel to Traefik's overlay network and add a router for the panel's hostname targeting container port `8080`. Set a high priority such as `1000000` on the panel's router so it takes precedence for the panel's hostname. Keep the panel and agents on their shared stack network. Set `PANEL_AGENT_SERVICE` to `<stack-name>_agent` if the stack is named anything other than `panel`.

Set `PANEL_TRUSTED_PROXY_SERVICE` to your reverse proxy's Swarm service name (for example, `panel_traefik`), or set `PANEL_TRUSTED_PROXIES` to its fixed addresses.

On a cluster with multiple managers, pin the panel to the manager that holds its SQLite volume to prevent Swarm from starting it on another manager, where it can open an empty database, create a new admin, and show no deploy history. See [panel update and roll back](docs/operations.md#panel-update-and-roll-back) for updating a manual deployment.

### Image tags and settings

The installer defaults to `ghcr.io/modularnost/panel:latest`. The manual
`stack.yml` pins both services to one release and its multi-platform digest.
To update a manual stack, set `PANEL_IMAGE` to the chosen release image and
redeploy. Keep that value for future redeploys. In Portainer, set it in the
stack's environment.

| Tag | |
| --- | --- |
| `latest` | the last release; what you want on a server |
| `0.1.0`, `0.1` | a specific release, or the latest patch of a minor |
| `edge` | the last commit on `main`; for trying a fix before it is released |
| `sha-abc1234` | one exact commit |

New images include an SPDX SBOM for each platform. To retrieve the inventory
for a published image, pass its digest reference to Buildx:

```sh
docker buildx imagetools inspect 'ghcr.io/modularnost/panel@sha256:<digest>' \
  --format '{{json (index .SBOM "linux/amd64").SPDX}}'
```

Use `linux/arm64` for the ARM image.

To run your own build instead:

```sh
docker build -t modularnost:latest .
export PANEL_ADMIN_PASSWORD PANEL_MODULE_SECRET
PANEL_IMAGE=modularnost:latest docker stack deploy -c stack.yml panel
```

On a multi-node cluster the image must come from a registry every node can
reach — a locally built one exists only on the machine that built it, and the
agent will not start anywhere else.

The panel needs `/var/run/docker.sock` on a manager. A read-only mount
still permits Docker API calls. Keep the socket private.

| Variable | Default | |
| --- | --- | --- |
| `PANEL_ADDR` | `:8080` | |
| `PANEL_DB` | `/data/modularnost.db` in the image, `modularnost.db` when run from source | SQLite file |
| `PANEL_ADMIN_USER` | `admin` | first start only |
| `PANEL_ADMIN_PASSWORD` | generated | first start only |
| `PANEL_MODULE_SECRET` | new on every start | master secret for module tokens and node credentials; pin it if you run agents or firewalls |
| `PANEL_AGENT_SERVICE` | unset | agent service name, e.g. `panel_agent`; unset means single-node |
| `PANEL_AGENT_PORT` | `8080` | port the agents listen on |
| `PANEL_AGENT_PUBLIC_KEY` | unset | raw standard base64 Ed25519 public key for agent requests; if unset, the agent checks legacy tokens using `PANEL_MODULE_SECRET` |
| `PANEL_AGENT_PROBE_KEY` | unset | 32-byte hex key for registry probes; required with `PANEL_AGENT_PUBLIC_KEY`, derived from `PANEL_MODULE_SECRET` on legacy agents |
| `PANEL_MODE` | unset (panel) | `agent` serves node stats and local Docker operations, `firewall` applies node firewall rules, `firewall-clear` removes those rules and exits, and `node-credentials` reads the master secret from stdin, prints the two agent keys and firewall token, and exits |
| `PANEL_HOST_DISK_PATH` | unset | optional mount on the Docker data filesystem for the Overview disk reading |
| `PANEL_NODE` | Docker node name for the agent, OS hostname for the firewall | node name reported to the panel |
| `PANEL_CORE_URL` | unset | panel URL required in `firewall` mode |
| `PANEL_FIREWALL_TOKEN` | unset | firewall token for authenticating to the panel; falls back to derivation from `PANEL_MODULE_SECRET` |
| `PANEL_FIREWALL_SSH` | unset | comma-separated SSH ports to keep open in addition to `22` |
| `PANEL_FIREWALL_KEEP` | unset | initial allowed ports, e.g. `10050/tcp,53/udp` |
| `PANEL_NETWORK` | detected | overrides the default network for modules |
| `PANEL_INSTALL_MODE` | unset | installer mode for the manual update command |
| `PANEL_PORT` | unset | published port for existing-Swarm installer updates |
| `PANEL_CONFIG` | unset | custom host config directory for installer updates |
| `PANEL_UPDATE_CHECK` | on | `off` stops the panel from asking GitHub for new releases |
| `PANEL_STACK_FILE` | unset | the installer's compose file, mounted into the panel: an update from the panel retags its image lines |
| `PANEL_REGISTRY_KEY_FILE` | unset | path to a file with a 32-byte hex key for saved private registry tokens |
| `PANEL_TRUSTED_PROXY_SERVICE` | unset | reverse proxy's Swarm service name. The panel resolves its task addresses every 30 seconds |
| `PANEL_TRUSTED_PROXIES` | unset | addresses or CIDR ranges of the proxies in front of the panel, comma separated; see [Users and API tokens](docs/operations.md#users-and-api-tokens) |

The container health check uses `PANEL_ADDR` to reach `/healthz` in panel
mode and `/health` in agent mode. The firewall has no HTTP listener, so
the installer disables its health check.

## Screenshots

![Service overview showing the image, redeploy action, and CPU, memory, and network usage for each replica](docs/screenshots/service-overview.webp)

![Live logs for replica 2 of the storefront API, with a history selector and pause control](docs/screenshots/service-logs.webp)

## Modules

Modules are separate Swarm services that the panel discovers by labels. Administrators can browse **Modules → Catalog** or use **Install from image** for third-party and private images. See the [module catalog](docs/catalog.md) to install modules and the [module contract and service labels](docs/modules.md#service-labels) to write one.

## Project links

See the [documentation index](docs/README.md) for the guides, [CONTRIBUTING.md](CONTRIBUTING.md) for the project workflow, and [Architecture](docs/architecture.md) for design decisions and development notes.

The [GitHub Releases page](https://github.com/modularnost/panel/releases) is the changelog.

See [SECURITY.md](SECURITY.md) to report a vulnerability privately.

## License

[Apache License 2.0](LICENSE). Dependencies and their licenses are listed in
[THIRD-PARTY.md](THIRD-PARTY.md); attributions that other licenses require are
carried in [NOTICE](NOTICE).
