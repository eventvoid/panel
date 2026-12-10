# Swarm resources

## Secrets

Administrators can open **Cluster → Secrets** to see secret names, creation times and consumer services. Select a secret to inspect its metadata and see the services, stacks and container paths that use it. Use **Create secret** to enter a value or upload a file up to 500 KiB. Swarm secrets are immutable, and the panel accepts the value only at creation.

On a secret’s detail page, use **Attach manually** to mount it on a standalone service under `/run/secrets`. To rotate it, create a replacement with a new name, then use **Rotate secret** to select the replacement and preview the attachments to update. Rotation keeps the target filenames. You can also **Detach** an attachment. Swarm may restart tasks after any of these changes.

For a service in a stack, edit the secret reference in Compose and redeploy. Before deleting a secret, replace or remove all active attachments and check saved Compose files for references.

## Configs

Administrators can open **Cluster → Configs** to list configs and their consumer services. Select a config to see where it is mounted, read its text or use **Download config** to save its contents, including binary files. Use **Create config** to enter text or upload a file up to 500 KiB.

Use **Attach manually** to mount the config on a standalone service at an absolute container path. Use **Create replacement** to make a new immutable version and **Replace on services** to choose the standalone attachments to update. Replacement keeps their container paths. You can also **Detach** an attachment. Swarm may restart the affected tasks.

For a service in a stack, edit the config reference in Compose and redeploy. Before deleting a config, replace or remove all active attachments and check saved Compose files for references.

## Volumes

Open **Cluster → Volumes** to search named local volumes or filter them by node. The inventory shows the driver and service consumers, and marks nodes whose volumes are unavailable. Select a volume to inspect its node, metadata and consumers. A service’s **More → Volumes** page lists its mounts, container paths and access modes.

Use **Create volume** to create a named volume on a selected node. To mount one from its detail page, use **Attach to service**, enter an absolute container path such as `/data`, and choose whether the mount is read-only. Administrators can also attach a volume from a service’s **More → Volumes** page. The panel pins the service to the volume’s node, and Swarm may restart its tasks. For a service managed through Compose, declare the mount and placement there so they persist on redeploy.

Deleting an unused volume permanently removes its data. Remove service and container consumers before deleting it.

## API and catalog bundles

### Swarm Secrets

Administrators can list metadata and attachments at `GET /api/v1/secrets` and create an immutable version with `POST /api/v1/secrets`. Send a name and base64-encoded `data`; the response contains the ID. Secret bytes are accepted only when creating a version.

Use `PUT /api/v1/services/{id}/secrets` with a `target` filename under `/run/secrets` and a `resource` name or ID. To rotate, create a new version and set the same target to its ID on each consumer. Omit `resource` to detach. `DELETE /api/v1/secrets/{id}` requires the secret to be unused.

For a catalog stack, the digest-pinned bundle contains Compose files with a service named `module`. Declare secret aliases under top-level `secrets` with `external: true` and reference them only on the services that need them. In the confirmed catalog install request, send a `secrets` mapping keyed by those aliases. For each alias give either `{"existing":"secret-id-or-name"}` or `{"create":{"name":"new-version","data":"base64-value"}}`. Docker mounts the selected secret. The panel sends only references to Compose and removes unused secrets it created if deployment fails. Uninstall leaves secrets available for explicit deletion.

### Swarm Configs

Administrators can list configs at `GET /api/v1/configs`, inspect a config at `GET /api/v1/configs/{id}`, and create an immutable version with `POST /api/v1/configs`. Creation accepts a name and base64-encoded `data`. Inspecting a config returns its contents and consumer services.

Use `PUT /api/v1/services/{id}/configs` with an absolute container `target` and the `resource` name or ID. Set the same target to a new version to swap the config. Omit `resource` to detach it. Use `DELETE /api/v1/configs/{id}` after all consumers have detached.

A catalog bundle can declare `configs: {caddy: {file: assets/Caddyfile}}` and use `configs: [{source: caddy, target: /etc/caddy/Caddyfile}]` on a service. Paths are relative to the root of the approved bundle. The panel creates a version from that file and passes only its reference to Compose. On an unsuccessful install it removes unused configs created by the attempt.

### Named local volumes

List local volumes and service attachments at `GET /api/v1/nodes/{node}/volumes`. Inspect, create or explicitly delete a volume by name on that node using `GET`, `PUT` or `DELETE /api/v1/nodes/{node}/volumes/{name}`. Deletion requires a volume with no service or container consumers.

Mount an existing volume using `POST /api/v1/services/{id}/volumes` with `node`, `name`, an absolute `target`, and optional `read_only`. The panel pins the service to the selected node to keep the same data after redeploy. A worker must have a reachable panel agent to manage its local volumes.

A catalog stack declares aliases under top-level `volumes`, for example `volumes: {data: {}}`. Attach the alias using the long form `{type: volume, source: data, target: /data}`. The confirmed install can include `volumes: {"data":{"node":"node-id","name":"existing-data"}}`. Omit the volume name to provision the catalog default on that node. The same service must use volumes on the same node. For a single-service catalog entry with persistence, use the singular `volume` selection.

Subsequent installs reuse the recorded node and volume name. If a recorded node is unavailable or its volume is missing, installation stops. Volumes survive uninstall and failed installation and can be deleted explicitly once unused.
