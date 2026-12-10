# Architecture

Why this project is shaped the way it is: the decisions, their reasons, and the
things it deliberately will not do. Read this before proposing a feature — it
answers most "why not just…" questions, and says which answers are settled.

## Scope and non-goals

The core deploys ready-made images and operates stacks and services in Docker Swarm. The core runs without modules. Optional modules provide separate workflows such as building images or storing metrics history. Modules use the panel's HTTP contract and permissions.

The panel supports a new server with its own Traefik and an existing Swarm with its own reverse proxy. See the [installation guide](../README.md#installation).

**Non-goals**

- Plain Docker or standalone Docker Compose as a second deployment backend (ADR 1).
- Go plugins or direct Docker socket access for modules (ADR 3).
- Managing application routing through the Traefik API or by writing Traefik configuration directly (ADR 4).
- Image build workflows in the core. Builder's catalog provisioning is an open decision ([ADR 10](#10-builder-infrastructure-in-the-core)).
- Built-in monitoring history, historical charts, thresholds or alerts. The core shows current resource usage (ADR 5).
- Module-supplied HTML, CSS or JavaScript running in the browser (ADRs 7 and 8).

## Technology stack

- **Language**: Go (the only backend language of the core; static build, single
  binary)
- **Orchestration**: the Docker Swarm API via the `moby/moby/client` SDK —
  **Swarm only**, with no support for plain Docker/docker-compose as a separate
  backend (see the ADR below)
- **Database**: SQLite (see the "Database" section)
- **Frontend**: a React + TypeScript SPA (Vite, Bun for install and scripts)
  over the JSON API, embedded in the binary (see ADR 6)
- **Docker API access**: only over the Unix socket on a manager node; never
  expose `docker.sock` externally without an authenticating layer in front

## Architectural decisions (ADR-style, do not revisit without explicit discussion)

### 1. Docker Swarm only, no plain Docker support

Even a single-node deployment initialises Swarm (`docker swarm init` with no
parameters). This gives one API contract (`ServiceList`, `ServiceUpdate`,
overlay networks, rolling updates, health checks out of the box) regardless of
node count. Supporting two backends (`DockerBackend` / `SwarmBackend`) is a
deliberately deferred idea — do not build it "just in case".

### 2. Docker Swarm is the source of truth; the DB holds only what Swarm lacks

Never duplicate in the database anything that a live query to the Docker API can
answer: the list of services, replicas, health, the current image/tag, labels
(including Traefik labels), the list of nodes. Cache in memory with a short TTL,
not in the database. Reason: avoid the UI drifting from the real cluster state.
A panel that reports a service as healthy after it has crashed is worse than no
panel — it is trusted and wrong.

2026-11-29. Label partial data explicitly. Error rows carry `partial: true` when nodes fail to report, and the UI warns that the numbers cover only part of the cluster. The Nodes page marks nodes whose IPv6 rules failed to apply.

### 3. Modules are separate Docker services, not Go plugins

Do not use the Go `plugin` package (`.so`) — it binds fragilely to the compiler version, cannot be unloaded at runtime, and offers no fault isolation. A module is a separate service in the Swarm stack that marks itself with [service labels](modules.md#service-labels).

The core discovers modules by scanning services for those labels (the same
discovery mechanism the panel's own functionality uses) and talks to a module
over HTTP inside the overlay network:

```text
GET  /manifest   -> {contract, name, version, contributions[], permissions[]}
GET  /health
POST /action/*   -> the module's own actions
```

A module gets **no** direct access to `docker.sock`. If a module needs to act on
Swarm (updating a service, say), it must ask the core through the core's
internal API with a token — the core remains the single point that holds Docker
API access. That limits the damage a buggy or dishonest third-party module can
do.

**Permission approval (decided 2026-11-29).** A module installed outside the catalog can use only permissions both declared in its current manifest and approved by an administrator. The panel stores approvals in SQLite by lower-case module name because they belong to the panel. Discovery grants no permissions automatically, including after an upgrade. Catalog modules use the approvals pinned to their service labels.

A module may be implemented in any language as long as it honours the HTTP
contract. The core being written in Go does not constrain that.

The **node agent** is not a module. Cluster-wide container stats need a reader on every node, and that reader must hold `docker.sock` — which modules never get. So the agent is the panel's own binary in `PANEL_MODE=agent`, deployed as a `global` service. Keep it that way: if a future feature needs the socket on every node, extend the agent rather than granting a module access. Installer-managed agents verify the panel's requests with a public signing key and decrypt registry probes with a dedicated key.

### 4. Traefik is configured through labels, not integrated directly

The panel has no interaction of its own with the Traefik API. All the work
amounts to the panel offering a form or presets that translate into
`docker service update --label-add ...` on the target service. Traefik picks the
changes up through its own Docker provider. Never try to write Traefik
configuration directly (static files, a separate provider) — that is complexity
without a need at this stage.

### 5. Monitoring is linked to, not built in

Do not duplicate Grafana's functionality inside the panel. At most, store
`service_name -> grafana_dashboard_url` and render a deep link from the service
card. A full monitoring module (if there ever is one) is a separate Swarm
service following the module contract (see 3), not part of the core.

Where the line actually falls (refined 2026-08-24): **current numbers the core
already has are status, not monitoring**, and belong in the panel — the
Resources page and the per-service tab show CPU and memory the same way they
show replica counts. What stays out of the core is everything that needs
storage: history, charts, thresholds, alerting. That is what a monitoring module
or Grafana is for.

`GET /internal/stats` exposes the same numbers to modules (see the agent in 3).
`examples/metrics-module` is a skeleton demonstrating that permission, not a
feature — it renders what the panel already renders.

### 6. A SPA over a JSON API (decided 2026-10-14)

The UI is a React + TypeScript single-page app talking to `/api/v1`. The reason
is the work ahead, not the current screens: live status, logs and later
features want client state, and one API serves scripts and CI as well.

- the built bundle is embedded in the binary: still one binary, one image
- the SPA is served at `/`; the server renders no HTML of its own. A
  module's page is the SPA route `/module/<name>/`, drawn from the module's
  document (ADR 8)
- `/api/v1` is the contract for the UI and external clients, authenticated as
  today (session cookie or token); `/internal/*` stays the module API
- the SPA draws what modules contribute to its own screens (see ADR 7)
- the API is written with Huma: `api/openapi.json` is generated from the
  handlers and committed, and the TypeScript types are generated from it
- API failures include an error code. For Docker, SQLite and other backend
  failures, check the panel logs for details.
- state-changing requests accept only `application/json`, which a plain HTML
  form cannot send: that is the CSRF guard

### 7. A module is a set of contributions (decided 2026-10-14)

A module is more than a page of its own: it needs a tab on a service, an action
on the services list, a menu entry. The manifest says where, and the panel draws
it.

**Trust.** A module is code the administrator installed, so it is trusted. Even so
it never sees the user's session: the panel asks the module itself, server to
server, and nothing the browser sent, cookies included, goes along. A module
draws nothing in the browser, so it shares no origin with the panel.

**The manifest uses contract 3.** See [the module contract](modules.md#the-contract)
for an example and the complete schema.

- A contribution names a **slot**, a title, a path on the module, a
  minimum role and, for a tab, labels the service must carry. The slots are
  `nav`, `service.tab` and `services.action`; the list grows as real modules
  need more.
- A slot or a field the core does not know is **ignored**, so a module written
  for a newer panel loads on an older one. A change that cannot be made that way
  raises `contract`; a manifest of another contract is shown as failed, with the
  reason. We break rather than carry two shapes before 1.0.
- The **role belongs to the contribution** and is enforced by the core, by the
  longest declared path that is a prefix at a `/` boundary; a path nothing
  covers needs `operator`. The SPA hides what a role cannot use, but only as a
  courtesy.
- **Who is looking** is told to the module in signed headers (`X-Panel-User`,
  `X-Panel-Role`, `X-Panel-Time`, `X-Panel-User-Sig`), an HMAC keyed with the
  module's own token: the module can verify it and holds no shared secret.
- **Context** (the service a tab is on) comes from the slot, as query
  parameters of the request. It is a convenience: anybody can write that
  query, so the role check, not the context, is what protects an action.

**Rendering.** A contribution is a document the panel draws: see ADR 8. Until
2026-10-22 it could also be a page in a frame; that mode is gone (ADR 8).

**Not chosen.** A JavaScript bundle per module loaded into the panel's page:
it would run with the panel's privileges and bind modules to the SPA's
libraries, which is a different trust model from "any language, a separate
service" (ADR 3).

**Open.** Core-to-module events and more rights on `/internal` come with the
first module that needs them.

### 8. A module may describe its page and let the panel draw it (decided 2026-10-15)

Most module pages are a few numbers, a table, a chart and a form. The module
describes the page and the panel draws it: in its own look, with its seed color,
dark scheme and phone layout, and with no module code in the browser.

- **The only mode** (changed 2026-10-22, #96). The first version kept framed
  HTML pages beside this one, for what the vocabulary cannot say. Nobody needed
  it: heavy tools such as Grafana are linked to (ADR 5), not framed. Removing it
  took the HTML proxy, `/static/` and the `render` field with it, and raised
  `contract` to 3.
- **The document.** A `GET` on the contribution's path answers
  `{"ui": 1, "blocks": [...]}`; the role, the signed identity and the context are as in
  ADR 7. The first vocabulary: text, stat, key-value list, table, meter, chart,
  banner, link, code, button, form (text, select, switch), and a select that
  re-requests the page with a query parameter, for the range of a chart. Text
  is only text: no HTML, styles or scripts. A link points inside the panel or to
  `https`. Size, block and point counts are limited. A block the panel does not
  know is shown as unsupported and the rest still draws, the same rule as an
  unknown slot.
- **Charts.** The panel draws the points a module sends. The module keeps the
  history (ADR 5).
- **Actions.** A button or form `POST`s to the module's `/action/*` with the
  signed headers and the role of that path. A destructive one asks first, in the
  panel's dialog.
- **Updates come from the module, not from polling.** The module tells the core
  that a page changed (`POST /internal/ui/changed`, with its token, for its own
  pages only), the core relays it over a stream to open browsers, and each
  browser refetches the visible page as its own viewer, so a role never gets a
  page it may not see. It is also fetched on open and on reconnect. An event
  says "refetch", not what changed: the document stays the one source of truth.
  This is the opposite direction to the core-to-module events of ADR 7.

**Not chosen.** An expression or data-binding language: the module puts the
data in the document. Module-supplied HTML, CSS or JavaScript in the panel's
page (ADR 7). A vocabulary ahead of the modules: a block is added with a real
module that needs it.

See [the module contract](modules.md) for block schemas and change events.

### 9. A node firewall of our own (decided 2026-10-15)

A fresh install left the swarm's ports (2377, 7946, 4789) on the public
interface: `docker swarm init` listens everywhere, and nothing restricted it.
The panel holds the cluster, so the host it starts on is not left that way.

- **A service with the host's network.** `PANEL_MODE=firewall`, the panel's binary, global, with `network: host` and `cap_add: NET_ADMIN` and no Docker socket. A Swarm service cannot be privileged, and the host's `iptables` need the host's network namespace. It is separate from the agent on purpose: the agent reads the socket and is on the overlay; this one changes the host and must not be. It listens on nothing, so the host gains no port: it asks the panel at its public address (`PANEL_CORE_URL`, a host-network container is off the overlay), authenticates with a dedicated firewall token, applies what it is told and reports back.
- **One mechanism, ours.** One chain, `MODULARNOST`, hooked into `INPUT`, rebuilt
  atomically with `iptables-restore` when the desired rules or the managed
  rules in the kernel change, for IPv4 and IPv6. Not `ufw`:
  Debian has none, and two firewalls on one host confuse each other. In order:
  established traffic, loopback and the Docker bridges, SSH (the port or ports
  `sshd` listens on, and 22 always, whatever the panel says), the allowed ports,
  the swarm's ports for the nodes' addresses and ESP, then drop. A rule set that
  cannot be applied leaves the previous one; a stopped service leaves its rules
  in the kernel, which fails closed.
- **Closes what we opened, breaks nothing else.** The swarm's ports are closed
  to everyone but the nodes, whose addresses come from Swarm itself, and to a
  server that was allowed to join, which the Nodes page asks for before the
  join. What the host already listened on before the install is allowed and
  listed, and it is the starting point of the Ports page.
- **The overlay is created encrypted, when the kernel can.** It cannot be
  encrypted afterwards, and on one node it costs nothing. Docker does it with
  IPsec, which needs the `esp4` module; some images switch it off, and an
  encrypted overlay then carries nothing between servers. The installer
  creates the network plain there and says so (WireGuard instead is #94).
- **Published ports are closed by a second chain.** A port a container
  publishes is redirected (DNAT) before `INPUT`, so `MODULARNOST-FWD`, hooked
  into `DOCKER-USER`, drops what was redirected unless its original port is
  allowed; traffic from the docker bridges is not touched. Docker keeps
  `DOCKER-USER` across restarts and the service restores the jump every 30
  seconds if it is gone.
- **Allowed ports live in the database,** not as service labels, which a
  `docker stack deploy` would remove. The installer's list of earlier
  listeners is copied in once; the Ports page changes it from there.

**Not chosen.** `ufw`. Listening on loopback: a worker has to reach 2377.
Putting the rules in the panel or the agent: they would need the host's network.

### 10. Builder infrastructure in the core

Status: proposed, needs the maintainer's decision.

The core provisions BuildKit, the registry and the pull proxy for the approved Builder catalog stack. BuildKit runs with `SYS_ADMIN`, `NET_ADMIN` and `SYS_PTRACE`, with seccomp unconfined and AppArmor disabled. The core pins the BuildKit image by digest and checks hard-coded SHA-256 hashes for the bundle's `buildkit-worker.json`, `scripts/buildkitd.toml` and `scripts/buildkitd-network.sh`. This Builder-specific provisioning crosses the boundary set by the scope, which assigns image builds to modules, and ADR 3, which defines modules as separate services behind an HTTP contract.

Files involved include [BuildKit provisioning](../internal/docker/buildkit.go), [registry and pull proxy provisioning](../internal/docker/managed_registry.go), [catalog bundle loading](../internal/docker/module_bundle.go), [catalog routing](../internal/web/api_module_catalog.go), [Builder installation](../internal/web/api_managed_builder.go), [registry setup and verification](../internal/web/api_managed_registry.go), and the [catalog](../web/src/pages/ModuleCatalog.tsx) and [Builder setup](../web/src/pages/BuilderSetup.tsx) screens.

- Accept Builder provisioning as a deliberate exception. Limit it to administrator setup of the approved Builder stack, its reviewed BuildKit recipe and digest-pinned worker, and its registry and pull proxy on separate build and private pull overlays. The module itself keeps the HTTP contract and has no Docker socket access.
- Generalise provisioning into a catalog contract for approved service recipes. Define how the catalog records approval, image and file digests, and requested privileges so the core can validate and provision a recipe without module-specific code.

Decide which option to adopt.

### 11. Package layering

Status: proposed.

`internal/docker` contains Docker API operations and catalog logic. [catalog_configs.go](../internal/docker/catalog_configs.go), [catalog_secrets.go](../internal/docker/catalog_secrets.go) and [catalog_volumes.go](../internal/docker/catalog_volumes.go) handle catalog resources. [module_stack.go](../internal/docker/module_stack.go) renders and protects stack definitions, [module_bundle.go](../internal/docker/module_bundle.go) reads bundles, and [buildkit.go](../internal/docker/buildkit.go) and [managed_registry.go](../internal/docker/managed_registry.go) provision Builder infrastructure.

`internal/web` has 37 non-test Go files. It contains HTTP handlers as well as orchestration. [catalog_stack.go](../internal/web/catalog_stack.go) prepares and installs catalog stacks and waits for readiness. [api_managed_builder.go](../internal/web/api_managed_builder.go) registers the HTTP endpoint and coordinates BuildKit provisioning, a registry pull check and Builder deployment.

One option is a service layer package between the HTTP transport and the Docker adapter to hold the deployment workflows.

### 12. WireGuard between nodes when IPsec is unavailable

Status: proposed, needs the maintainer's decision.

Date: 2026-11-29

**Context.** Docker's `modularnost` overlay uses `--opt encrypted` with IPsec. Some images disable `esp4` with `install esp4 /bin/false`, including Debian 13 cloud images reported in #94. An encrypted overlay silently drops traffic between nodes on these hosts. A plain overlay works and carries traffic in the clear.

**Already in place.** The [installer](../scripts/install.sh) tries `modprobe esp4` and checks `/proc/modules` if it fails. When `esp4` is unavailable, it creates a missing overlay without `--opt encrypted`, sets `NET_PLAIN`, and warns at the end. It reuses an existing overlay and warns if it is encrypted on a host without `esp4`. The [firewall](../internal/firewall/firewall.go) limits UDP 4789 to Swarm peers and servers temporarily allowed to join, as documented in [Ports](../README.md#ports).

**Decision outline.**

- **Installer.** Choose one transport per cluster. On a new install, try `esp4` first and create the encrypted overlay if it works. Otherwise probe kernel WireGuard, bring up `wg0` on the first manager before `docker swarm init`, and create a plain overlay carried by the tunnel. Refuse to create the cluster if neither works and tell the operator which kernel support is missing. Joining nodes must support the cluster's chosen transport.
- **Panel.** Assign unique tunnel addresses from `10.99.0.0/16`. A new SQLite migration adds `wireguard_peers` with `tunnel_ip` (primary key), `public_key` (unique), `endpoint_ip` (underlay address), `node_id` (unique, `NULL` until joined), and `expires_at` (for pending peers). The panel imports the first manager's public key and addresses from installer bootstrap data and distributes the peer list.
- **Firewall service.** The existing host-network service with `NET_ADMIN` maintains `wg0` and its peers with `ip` and `wg set`. In `MODULARNOST` it allows UDP 51820 only from registered peers' underlay addresses, including pending enrollments. On each WireGuard node, use its `wg0` address for both `--advertise-addr` and `--data-path-addr` on `docker swarm init` or `docker swarm join`. Allow Swarm's inter-node ports only over `wg0` and block them on the underlay in both directions.

**Joining a server.** Today an admin enters the server's address in **Nodes → Add a server**, which [opens the Swarm ports temporarily](../internal/web/api_firewall.go) and gives the admin a role-specific Docker join command. In WireGuard mode, the same approval would allow UDP 51820 and issue a short-lived, single-use enrollment token scoped to that address and role. The Nodes page would show a script that installs `wireguard-tools`, checks kernel support, generates a key pair locally and submits the public key to the panel over HTTPS with the token. It fetches the assigned tunnel IP, peers' public keys and endpoints, and the manager's tunnel address and role-specific Swarm join token. The script brings up `wg0`, waits for a handshake and manager reachability through it, then joins. The panel binds the pending peer to the Swarm node once it appears at its assigned tunnel address. Revocation or expiry removes peers that have yet to join.

**Keys.** Each node generates and keeps its private key in root-only storage. The panel receives only public keys because a node secret should stay out of the panel database and its backups. Rotate one node at a time by generating a replacement locally and having the panel replace the public key at the same tunnel address. Expect a brief interruption while peers apply the change. When removing a node, revoke its key and any pending enrollment, remove it from peers' WireGuard and firewall rules, then release its address. Delete the local key when decommissioning the host.

**Existing clusters.** Changing the advertised address requires nodes to leave and rejoin over WireGuard. The first version would document a manual cutover in a maintenance window. Back up Swarm state and the panel database, stage the mesh, and drain and rejoin nodes with both address flags set. Keep a manager reachable on the mesh for joins and preserve manager quorum throughout, adding a temporary manager if needed. Recreate the overlay without `--opt encrypted` if it was encrypted and redeploy the attached stacks. A cluster that cannot preserve quorum needs a planned rebuild.

**Failure.** If `wg0` goes down, inter-node traffic stops. Keep the underlay blocks in place even when the tunnel or panel is down. Restore the blocks and local WireGuard state at host boot before Docker starts, then let the firewall service reconcile with the panel. On **Nodes**, show WireGuard as up, degraded, down or unknown next to each node's firewall status. A missing or stale report is unknown.

**Not chosen.** IPsec only leaves affected hosts unable to use an encrypted multi-node overlay. WireGuard everywhere adds setup on hosts where IPsec works. A userspace WireGuard sidecar per service leaves Swarm's own traffic outside the tunnel. Tailscale or Headscale adds a separate dependency and control plane.

**Open questions for the maintainer.**

- Should `10.99.0.0/16` be configurable at install time for hosts with overlapping routes?
- Should the first version require a stable, mutually reachable UDP endpoint on every node, or support NAT and changing addresses?
- What enrollment expiry and operator recovery flow should we use when a script stops after redeeming its token?
- Should the first release support the documented cutover for existing clusters, or ship for new clusters first?

## Database (SQLite)

SQLite stores panel-owned data: saved Compose, deploy history, the audit log, webhooks, users and tokens, firewall rules, module permission approvals, and encrypted registry credentials. Swarm remains the source for live state. The [migrations](../internal/store/migrations) define the schema.

Run one panel replica. If the database volume is local to a node, pin the
panel there. Back up the volume before upgrading and the registry encryption
key separately if you use saved credentials.

### Upgrades and rollback

Migrations only go forward. Rolling back the panel image leaves the database at its migrated schema. Restore the pre-update copy separately to roll back the database. The panel takes that copy before a self-update and shows its path on the Updates page.

The store skips migrations when it opens a database whose schema version is newer than the binary's. A panel started on a newer schema keeps running, logs a warning at startup and shows a warning on the Updates page.

## Development and releases

See [CONTRIBUTING.md](../CONTRIBUTING.md) for the workflow, verification, coding
rules and release steps.

```sh
go test ./...
```

The version shown in the UI and on `/healthz` is stamped at build time. A plain `go build` says `dev`.

```sh
go build -ldflags "-X main.version=$(git describe --tags --always)"
docker build --build-arg VERSION=v1.2.3 -t modularnost:latest .
```

`GET /healthz` needs no authentication and answers `ok <version>` — that is what an uptime check or a load balancer should ask.

[internal/docker](../internal/docker) handles Docker API access. [internal/store](../internal/store) holds SQLite access and versioned migrations. [internal/web](../internal/web) contains the HTTP handlers and the embedded UI entry point. [internal/modules](../internal/modules) handles module discovery.

## Interface text

Use short labels and sensible defaults. Explain consequences that are hard
to infer, such as which services a deploy will remove. Put tutorials and
background information in the documentation.
