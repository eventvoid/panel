# Writing a module

A module is an ordinary Swarm service that the panel discovers by labels and
renders as one of its own pages. It is not a plugin inside the binary: it
crashes and upgrades separately, and can be written in any language as long as
it answers over HTTP. Module endpoints must respond directly to the panel's
requests. The panel treats `3xx` responses as errors.

The panel gives a module two things: places in its own screens (a menu entry,
a tab on a service, an action on the services list), and the right to ask the
core to do something to Swarm. Modules never get direct access to
`docker.sock` — that boundary is what limits the damage a third-party module
can do.

## Quick start

Start from [examples/metrics-module](../examples/metrics-module): a `ui` page,
the only kind there is. It sends blocks (numbers, a table,
charts with a range to pick), asks for a permission (`stats:read`), samples the
core on a timer and tells the panel when its pages changed. Note that the panel
already shows those numbers on its own Resources page — that module is a
demonstration, not a feature to install.
[examples/hello-module](../examples/hello-module) is the smaller one: a page
with a form whose action asks the core to redeploy a service. Then:

```sh
docker build -t my-module:latest .
docker service create --name my_module \
  --network "$PANEL_NETWORK" \
  --label panel.module=true \
  --label panel.module.name=my \
  --label panel.module.version=0.1.0 \
  --env PANEL_CORE_URL="${PANEL_CORE_URL:-http://panel:8080}" \
  my-module:latest
```

Set `PANEL_NETWORK` to the panel's overlay network before running the command.
The installer uses `modularnost` by default. For a manually deployed stack,
use its private overlay network and set `PANEL_CORE_URL` to the actual panel
service address.

When running the example unchanged under a name other than `metrics`, also
set `PANEL_MODULE_NAME` to the value of its `panel.module.name` label.

Open **Modules → Installed** as an administrator after discovery and select
**Approve** to grant the permissions requested by the manifest. The entry
shows a discovery error if the panel could not load the module. A ready module
with a navigation contribution appears in the menu for the roles allowed by
that contribution.

## The contract

### Service labels

| Label | | |
| --- | --- | --- |
| `panel.module` | `true` | required, or the module stays invisible |
| `panel.module.name` | `hello` | the name of the module; changing it changes the token too |
| `panel.module.version` | `0.1.0` | display only |
| `panel.module.port` | `8080` | optional decimal number from 1 to 65535 without signs, spaces or leading zeros (default 8080) |

The core connects to `http://<swarm service name>:<port>`, resolved by Swarm's
DNS. Don't publish that port — from the outside the module is reachable only
through the panel, behind its authentication.

### `GET /manifest`

The only required endpoint. The core fetches it during discovery, every 15
seconds, with `X-Panel-Module` and `X-Panel-Token` set — that is how a module
receives its token, before any user request and again after the core restarts
with a new secret. Keep the latest one and use it to call back.

```json
{
  "contract": 3,
  "name": "hello",
  "version": "0.1.0",
  "contributions": [
    {"slot": "nav", "title": "Hello", "path": "/", "role": "operator"}
  ],
  "permissions": ["service:read", "service:update"]
}
```

| Field | |
| --- | --- |
| `contract` | required, `3`. A manifest without it, or with another number, makes the module show as failed |
| `contributions` | what the module adds to the panel, see below |
| `permissions` | what the module may ask the core for, see below |
| `name`, `version` | informational; routing uses the label values |

If `/manifest` is missing, returns anything but 200, or does not pass the
checks above, the module is listed as broken with the error text and stays out
of the menu.

### Contributions

A contribution is one thing the module puts into the panel. Every one has a
`slot` (where), a `title` (what the user reads), a `path` (the page of yours
it asks for), and optionally a `role`.

| Slot | Where it appears |
| --- | --- |
| `nav` | an entry in the side menu |
| `service.tab` | a tab on a service's page; `match` (labels the service must all carry) narrows it to the services that are yours |
| `services.action` | an action on the services list |

The panel shows the page: `nav` and `services.action` open it as a screen,
`service.tab` shows it inside the service's page and passes the service as
`?service=<name>&stack=<stack>&id=<id>`. A slot the panel does not know is
ignored, so a manifest written for a newer panel still loads on an older one.
The context is a convenience, not proof: anybody can write that query, so a
module that acts on it checks the caller's role (the headers below) like on any
other request.

`role` is the lowest role that sees the contribution **and may reach its path**;
it defaults to `operator`. The panel checks it on every request to the module,
by the longest declared `path` that is a prefix of the request path (at a
`/` boundary). So `{"path": "/", "role": "viewer"}` opens the whole module to
viewers, and `{"path": "/settings", "role": "admin"}` keeps `/settings` for
admins. A path no contribution covers needs `operator`.

### `GET /health`

The core does **not** poll it — it judges a module by its service replicas and
by the `/manifest` response. Add `/health` if you want a `HEALTHCHECK` in your
Dockerfile.

## UI pages

A contribution answers `GET <path>` with JSON, a document of blocks the panel
draws, in its own look, theme and phone layout:

```json
{"ui": 1, "blocks": [
  {"type": "choice", "param": "range", "value": "6h",
   "options": [{"value": "1h", "label": "1h"}, {"value": "6h", "label": "6h"}]},
  {"type": "chart", "title": "CPU", "unit": "percent", "sync": "time",
   "from": 1760500000, "to": 1760521600,
   "series": [{"name": "CPU", "points": [[1760500000, 3.1], [1760500600, 4.0]]}]},
  {"type": "table",
   "columns": [{"key": "name", "title": "Service"}, {"key": "mem", "title": "Memory", "type": "bytes"}],
   "rows": [{"name": {"text": "shop_web", "href": {"service": "shop_web"}}, "mem": 74190848}]}
]}
```

The panel asks as the signed-in viewer (the headers below) and only for a path
the manifest declared; the role of the contribution applies.
For a tab the context is in the query (`?service=<name>`), and
so is what a `choice` block set (`?range=24h`): the panel keeps it in its own
URL and asks again when it changes.
The panel parses and encodes these parameters before forwarding them. Repeated
values are preserved, and invalid query syntax returns HTTP 400.

`ui` is the version of the vocabulary: `1`. A block the panel does not know is shown as unsupported and the rest of the page still draws, so a module may use blocks of a newer panel on an older one. Text is only text: no HTML, no styles, no scripts. A document is refused over 1 MiB, 200 blocks, 8 series in a chart or 2000 points in a series. A manifest is refused over 64 KiB.

| Block | Fields |
| --- | --- |
| `heading` | `text`, `level` (`1` or `2`, default `2`) |
| `text` | `text`, `tone` (`muted`) |
| `banner` | `text`, `tone` (`info`, `warning`, `error`; default `info`) |
| `code` | `text` kept as written in a monospace box that scrolls, e.g. a build log; `title` |
| `stat` | `label`, `value`, `unit`, `caption` |
| `facts` | `items`: a list of `{label, value, unit}` |
| `table` | `columns`: `{key, title, type, align}`; `rows`: an object per row, keyed by column; `empty`: the text of an empty table |
| `meter` | `label`, `value`, `max`, `unit`, `tone` (`ok`, `bad`) |
| `chart` | `title`, `unit`, `from`, `to` (unix seconds), `series`: `{name, points: [[time, value], ...]}`, `sync`, `empty` |
| `choice` | `param`, `value`, `options`: `{value, label}`; picking one asks for the page again with `?<param>=<value>` |
| `link` | `text`, `href` |
| `button` | `label`, `action` (a path below `/action/`), `values` (fixed strings), `confirm` (a question the panel asks first), `tone` (`danger`) |
| `form` | `fields`, `action`, `submit` (the button's text), `confirm`; a field is `{name, label, type, value, options}` with `type` `text` (default), `select` (`options`: `{value, label}`) or `switch` |

A value is a string or a number, and a table cell may also be
`{"text": "...", "href": ..., "tone": "ok"}`. A column `type` is `text` (the
default), `number`, `bytes`, `percent`, `time` (unix seconds, shown in the
viewer's time zone) or `chip`. `unit` is `percent`, `bytes`, `bytes/s`, `count`
or `seconds`; the panel formats the number, so send it raw. Charts with the same
`sync` share one time axis and one cursor.

An `href` is one of `{"path": "/service?name=x"}` (a page of the module),
`{"service": "shop_web"}` (the panel's page of that service) or
`{"url": "https://..."}`. Nothing else is a link.

### Actions

A `button` or a `form` makes the panel send `POST <action>` to the module, as
the signed-in viewer, with the fixed `values` of the button or the fields of the
form as a JSON object of strings (a switch is `"true"` or `"false"`):

```http
POST /action/redeploy HTTP/1.1
Content-Type: application/json
X-Panel-User: ann
...

{"service": "shop_web"}
```

Answer `2xx`, optionally with `{"message": "redeployed"}`, which the panel shows
under the block; anything else is shown as the error, with the body as the
reason (up to 4 KiB). The panel then asks for the page again. The role is the
one of the longest declared `path` that covers the action, as for a page: give a
dangerous action its own `path` in the manifest with a higher `role`. An action
must use a canonical path below `/action/` without query, fragment, percent
escapes, backslashes, or path parameters. Its page must be declared as `ui`.

### Telling the panel a page changed

The panel does not poll. When what a page shows changes, say so:

```http
POST /internal/ui/changed HTTP/1.1
Host: panel:8080
X-Panel-Module: metrics
X-Panel-Token: <your token>
Content-Type: application/json

{"path": "/service"}
```

It answers `204`. Every browser that has that page open asks for it again, at
most once a second, and as its own viewer. No permission is needed, but the path
must be a `ui` contribution of the module that is calling: anything else is
`404`. An event says "ask again", not what changed. The panel sends a first
event after registering each browser connection, including reconnects.

Modules that sample through `GET /internal/stats` can add `?page_interest=1`
to that request. On success, the `X-Panel-Watched-Pages` response header gives
a snapshot of the caller's subscribed paths as form-encoded `path` values
(`path=%2F&path=%2Fservice`, for example), or `none` if nobody is subscribed.
After storing the sample, report changes only for paths listed in the hint.
If the header is absent or unrecognized, report as usual. A viewer that connects
after the snapshot fetches the page on connect and receives later updates.

## Who is looking

Every request the panel makes to the module, for a page or for an action, carries
`X-Panel-Module`, `X-Panel-Token` and who is looking, signed:

```http
X-Panel-User: ann
X-Panel-Role: viewer
X-Panel-Time: 1792000000
X-Panel-User-Sig: 3f9c…
```

The signature is an HMAC-SHA256, keyed with the module's own token (the one it
already holds), over `v1\n<user>\n<role>\n<time>\n<module name>`, hex-encoded.
A module that makes decisions by user or role verifies it and, if it cares
about replay, the time:

```go
mac := hmac.New(sha256.New, []byte(token))
fmt.Fprintf(mac, "v1\n%s\n%s\n%s\n%s", user, role, ts, moduleName)
ok := hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(sig))
```

The core already refused a request below the contribution's `role`; the headers
are for a module that wants finer lines than that.

## Asking the core to act

The module identifies itself with the same headers the core sent it:

```http
GET /internal/stats HTTP/1.1
Host: panel:8080
X-Panel-Module: metrics
X-Panel-Token: <whatever arrived in X-Panel-Token>
```

The token is an HMAC of the module name keyed with the core's secret. The core
stores nothing, and the token can't be forged without that secret.

| Endpoint | Permission | Returns |
| --- | --- | --- |
| `GET /internal/services` | `service:read` | services with their status |
| `GET /internal/stats` | `stats:read` | CPU, memory, network and block I/O counters per replica; `?service=<name>` narrows it |
| `POST /internal/services/{name}/update` | `service:update` | force-update, recorded in deploy history |
| `POST /internal/services` | `service:create` | creates a service from `{name, image, env, labels, replicas}`; `201` |
| `POST /internal/services/{name}/image` | `service:create` | moves a service **this module created** to the tag `{"tag": "..."}`, new task first; `403` for any other |

A service made through `POST /internal/services` joins the panel's network and publishes no port. Traefik HTTP router, service, and middleware names must match the service name or start with it followed by a hyphen, and routers cannot set `priority`. The core refuses all other `traefik.*` labels except `traefik.enable` and the `network` and `lbswarm` labels under `traefik.swarm.*` and `traefik.docker.*`. The core reserves `panel.*` and adds `panel.owner=<module>` so only that module can move the service to another image. Both calls are recorded in deploy history as `module:<name>`.

For authenticated pulls, save a pull-only token for the registry in the panel.
As a Swarm administrator, add `panel.module.pull-registry=<host[:port]>` to the
module's service labels. For Builder, use the same host as `REGISTRY_PULL`.
Every eligible node's Docker engine must be able to resolve and reach that host.
The core sends saved credentials to Docker on service creation and tag updates
when the image uses the approved host.

`/internal/stats` returns one object per replica:

```json
{"node":"worker-2","service":"api","stack":"shop","slot":1,
 "cpu":3.7,"mem":74190848,"mem_limit":2147483648,
 "net_rx":123456,"net_tx":654321,"block_read":789,"block_write":456}
```

`cpu` is percent of one core, the way `docker stats` reports it, so a busy 4-core replica reads above 100. `mem` excludes page cache. `mem_limit` is the memory limit Docker reports in bytes. For a container without a memory limit, Docker reports the node's total memory.

`net_rx`/`net_tx` and `block_read`/`block_write` are cumulative bytes since the
container started. Calculate a rate from two samples; a restarted container
resets its counters.

`node` is the node the replica runs on. A node whose agent cannot be reached comes back as a single row with `err` set instead of numbers — render it, do not drop it, or a broken node looks like an idle one. On a single-node install without agents every row carries that node's own name. The optional `partial` field is `true` on error rows for failed agent discovery or unresponsive nodes.

Successful module API responses with a body use JSON. `/internal/*` errors use the HTTP status code and a newline-terminated plain text message (`Content-Type: text/plain; charset=utf-8`). Use the status code to handle failures. `401` means a missing or invalid token or a module service missing from the cluster. For an authenticated module, `403` can mean a required permission is absent from the manifest, awaits approval, or is refused because the module tried to change the image of a service it did not create.

Add `?service=<name>` to `/internal/stats` when you only care about one
service. The panel then samples that service alone instead of opening a stats
stream to every container in the cluster — on a large cluster that is the
difference between a fast page and a slow one. Each call takes about a second
either way: CPU percent needs two samples to produce a delta, so poll on a
timer, do not block your page render on it.

A module installed outside the catalog can use only permissions that its current manifest requests and an administrator has approved for its module name. Its pages and navigation are available while permissions are pending. On the Modules page, **Approve** saves the full set currently requested and **Revoke** clears the approval. Catalog modules use the permissions pinned at installation. Request only the permissions the module needs so administrators can assess them before installing it.

## Gotchas

**The token arrives with the manifest request, not at startup.** Remember it
from every request the core makes (see `remember()` in
[metrics-module](../examples/metrics-module/main.go)) — a module that only reads
it from page requests cannot work while nobody is watching.

**Discovery is cached for 15 seconds.** Changed your manifest? Wait.

**Changing `panel.module.name` changes both the URL and the token.** Existing
links break.

**The core enforces the role of the contribution, not what your page does.**
It lets a user in when their role is at least the one of the longest matching
`path`, and everything else needs `operator`. If one page exposes both a view
and a dangerous action, give the action its own path with a higher `role`, or
check `X-Panel-Role` yourself.

## Checklist before publishing

Modules live in their own repositories, with their own CI and their own image —
that is the point of them being separate services. When yours works, add a row
to [catalog.md](catalog.md) so people can find it.

- [ ] `/manifest` returns valid JSON and a 200, with `"contract": 3`
- [ ] a page answers `{"ui": 1, "blocks": [...]}`; there is no HTML
- [ ] every contribution has the lowest `role` that is safe, and dangerous
      paths are covered by a higher one
- [ ] `permissions` lists only what is actually used
- [ ] the port is not published outside the cluster
- [ ] the service is on the panel's overlay network
- [ ] the image is built by your CI, not from a laptop
- [ ] `X-Panel-Token` never reaches the logs
