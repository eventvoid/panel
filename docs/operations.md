# Operations

## Navigation

**Overview** is the landing page. It groups workloads by stack and shows node resource usage, recent deployments and items that need attention. A replicated service with restart policy `none` or `on-failure` shows **Completed** in **Workloads** when every current replica task exits successfully. A failed replacement can appear under **Needs attention** even if an earlier run succeeded.

Open **Services** for the full list at `/services`. Each service keeps **Overview**, **Logs** and **Deploys** in its tab bar. Use **More** for **Networks**, **Volumes**, administrator pages such as **Traefik** and **Webhooks**, and module pages available to your role.

The sidebar groups infrastructure pages under **Cluster** and installed modules and the catalog under **Modules**. Administrators can find **Audit log**, **Webhooks** and **Users** in the **Settings** group. Open the **Settings** page for theme and accent color. **Updates** and **Registries** are on that page for administrators.

## Webhooks

In **Settings → Webhooks**, an administrator can create a hook for a service or stack. A service hook redeploys that service, and a stack hook redeploys the stack. You can also create a hook from the service’s **More → Webhooks** page.

Copy the URL when you create a webhook and send a `POST` to trigger it. The panel stores a hash and returns the secret path only at creation. Existing webhook URLs keep working after upgrade. Older database backups and proxy access logs can contain usable URLs, so protect those files and replace any webhook whose URL was exposed. The hook endpoint allows 60 requests per minute per client IP and returns `429` with `Retry-After` above that limit.

After pushing an image from CI, call the webhook URL.

```yaml
- run: curl -fsS -X POST https://panel.example.com/hook/${{ secrets.PANEL_HOOK }}
```

Store the secret path segment in the CI secret `PANEL_HOOK`. The request body is ignored. The secret in the URL authenticates the request. A deploy that has started can finish if the caller disconnects. Check **Deploys** for its outcome before retrying after a client timeout.

## Networks

Open **Cluster → Networks** to view Swarm overlay networks and the local networks on each node. Admins can create networks and remove unused user-defined networks. For local networks, choose a node and a driver. A node whose agent is unavailable is marked in the inventory. The network details show IPv4, IPv6, and MAC addresses alongside the container names.

Open **More → Networks** on a service to review its connections and aliases. Admins can stage connections and disconnections and apply them together. For a stack managed by the panel, review the updated Compose file before redeploying. For an external stack, change the source Compose file and redeploy it from the system that owns it.

## Nodes

Open **Cluster → Nodes** as an administrator to see each node’s role, status, availability, capacity, address and firewall status. Use **Add a server** to allow the new server’s address through the panel firewall, select a worker or manager role, and run the displayed join command on that server. The address is allowed for a day or until the node appears in the Swarm. See [installation ports](../README.md#ports).

- **active** allows Swarm to schedule new tasks on the node.
- **pause** keeps existing tasks running and stops new tasks from being scheduled there.
- **drain** removes the node’s Swarm tasks and lets Swarm reschedule eligible replicas on other nodes. Tasks with node or storage constraints may have nowhere to run.

The panel blocks pausing or draining an active manager when there is no other ready, active manager.

### Metrics across nodes

Docker has no cluster-wide stats API. A manager’s socket sees only its own containers, so the panel image also runs as a `global` agent service. The panel finds replicas through `tasks.<agent service>` and combines their reports. Agent endpoints for stats and local Docker operations stay on the overlay network. The panel warns when some nodes did not report.

[stack.yml](../stack.yml) includes the agent. Set a fixed `PANEL_MODULE_SECRET` on the panel and set `PANEL_AGENT_SERVICE` to the agent service name. The installer gives agents `PANEL_AGENT_PUBLIC_KEY` to verify signed requests and `PANEL_AGENT_PROBE_KEY` to decrypt registry probes. For a manual deployment, run the same panel image in `PANEL_MODE=node-credentials` and pass the panel’s master secret on stdin. Set the two agent variables from its output and remove `PANEL_MODULE_SECRET` from the agent service. With the supplied manual stack, agents use the same fixed secret as the panel and authenticate with legacy tokens.

On a single node, you can leave `PANEL_AGENT_SERVICE` unset and the panel reads the local socket. See the [resource sizing guide](resource-tuning.md).

Overview reports Linux host CPU and memory. To show free space on the Docker data filesystem, bind-mount a directory from that filesystem read-only into the panel and agents, and set `PANEL_HOST_DISK_PATH` to the mount path inside the containers.

## Private registry images

In **Settings → Registries**, save a pull token for the registry hostname (for example `ghcr.io` or `registry.example.net:5000`). Select that registry when deploying a stack or installing a module, and use image references from the same host. A stack can select one registry and still use public images. Deploys and webhooks reuse the saved selection. Paste new credentials under the same host to rotate the token.

The installer creates `/etc/modularnost/registry-key` on install or re-run. For a manual installation, generate a key with `openssl rand -hex 32`, mount the file into the panel and set `PANEL_REGISTRY_KEY_FILE`. Back up the key separately from SQLite. Both are needed to restore saved tokens. Use HTTPS for the panel and registry. Removing credentials in the panel does not revoke tokens already passed to Swarm. Revoke or rotate the token at the registry when removing access.

## Users and API tokens

Open **Settings → Users** as an administrator to add users, change their roles or passwords, and delete accounts.

| | viewer | operator | admin |
| --- | --- | --- | --- |
| View stacks, services, logs, deploy history, stats, networks, and volumes | ✔ | ✔ | ✔ |
| Redeploy services and stacks | | ✔ | ✔ |
| Create, edit, or delete stacks and delete services | | | ✔ |
| Access Nodes, Ports, Secrets, Configs, Registries, Updates, Traefik, webhooks, users, tokens, and audit log | | | ✔ |
| Manage networks, volumes, and module installations | | | ✔ |

Module access depends on each contribution's minimum role. Administrators approve the internal API permissions of modules installed outside the catalog on **Modules → Installed**.

In **Settings → Users → New token**, choose the owner, give the token a name, and optionally set a role cap and an expiry in **Days**. Leave **Days** blank for no expiry. A token's role can be the same as its owner's or weaker. Copy the token when it is created and store it as a secret. Use **Revoke** under **API tokens** to disable it.

```sh
curl -fsS -H "Authorization: Bearer ${PANEL_API_TOKEN}" \
  https://panel.example.com/api/v1/services
```

After five wrong passwords, the sign-in delay doubles per client address and per user name, up to a minute. During the delay the panel returns `429` with `Retry-After`. Behind a proxy the panel sees the proxy's address for every client, so it reads the client from `X-Forwarded-For` only when the request comes from a trusted proxy.

The panel combines the task addresses from `PANEL_TRUSTED_PROXY_SERVICE` with any addresses or ranges in `PANEL_TRUSTED_PROXIES`. The standalone installer sets the service name for its Traefik instance. The existing-Swarm installer publishes the panel directly and leaves both settings unset. Limit any configured ranges to addresses reserved for proxies.

The same trust check applies to `X-Forwarded-Proto: https` when a proxy terminates HTTPS. Over HTTPS, the panel sets secure session cookies and sends a one-year HSTS policy with its web UI responses. The policy applies only to the panel's hostname.

Expired sessions and API tokens are cleaned up at startup and every six hours.

## Audit log

Admins can review the last 90 days of write requests under **Settings → Audit log**.

## Deploys and history

Open **Deploys** for recent deploys recorded by the panel, or open a service’s **Deploys** tab for its history. Select **Load more** for older entries. Each row shows the time, target, source, who triggered it, status and any recorded error. API clients can paginate with `before_id` set to the last deployment ID on the preceding page. Service updates show the old and new image digests when available. Check the service’s replica status and logs to follow the Swarm rollout after a request succeeds.

From the service overview, **Redeploy** refreshes the image from the registry and asks Swarm to replace tasks. In **Stacks**, you can deploy and edit saved Compose files, redeploy them, and see the latest deployment recorded by the panel alongside the latest Swarm service update.

The service’s **Logs** tab streams logs over SSE. You can filter by replica or pause the stream. Lines from different replicas show their slot, such as `[1]` or `[2]`. Lines longer than 1 MiB end with `[line truncated]` and the stream continues with the next line.

### Editing Compose

Use the **Compose file** YAML editor when creating a stack or updating its saved configuration. The editor lists YAML and Compose issues with their line and column. Review those issues before deploying and check **Deploys** for the result returned by Docker. If the panel cannot read saved stack settings, it stops the deployment.

### Stack environment variables

In the stack editor, enter one `NAME=value` per line and reference it in the Compose file with `${NAME}`. For example, set `IMAGE_TAG=1.28` and use `image: nginx:${IMAGE_TAG}`. To pass a value to a container, reference it in that service's `environment` section. The panel exposes only stack variables and the Docker CLI's required settings to Compose interpolation.

The panel treats everything after the first `=` as the literal value. Use `NAME=` for an empty value. Remove a line and deploy to remove that variable. After a successful deploy, the panel saves the variables for editing and redeploying the stack. Stack variables are stored in plaintext in SQLite and are visible to panel admins. Use Docker Swarm secrets for sensitive values.

## Backup and restore

SQLite holds panel-owned data such as Compose files, deploy history, users, the audit log, webhooks, firewall settings, module permission approvals and encrypted registry credentials. Back up the registry encryption key separately if you use saved credentials. Swarm resources and data in application volumes need their own backups.

Run the backup on the node that holds the database volume. Keep the backup directory outside that volume. This is the command shown under **Settings → Updates → Manual update**. It uses the default volume `panel_panel-data` and database file `modularnost.db`. Adjust those names for your deployment.

```sh
docker volume inspect panel_panel-data >/dev/null &&
backup_dir=$(mktemp -d "$PWD/panel-backup.XXXXXXXX") &&
docker run --rm \
  --mount type=volume,source=panel_panel-data,target=/data,readonly \
  --mount "type=bind,source=$backup_dir,target=/backup" \
  alpine:3.22 sh -ec 'apk add --no-cache sqlite >/dev/null
    sqlite3 -batch -bail -readonly /data/modularnost.db ".backup /backup/modularnost.db"' &&
printf "Backup saved to %s/modularnost.db\n" "$backup_dir"
```

Restore the database while the panel service is stopped.

1. Choose a panel version compatible with the backup’s schema. To undo an update that ran a migration, use the previous image and the pre-update backup.
2. On a Swarm manager, scale the panel service to zero with `docker service scale panel_panel=0`, substituting your service name. Wait for the panel task to stop before touching the database.
3. On the node holding the volume, mount the volume in a temporary container or use its host mount point. Move the current database and any matching `-wal` and `-shm` files aside together to a directory outside the volume. Copy the backup into the configured database path and preserve the ownership and permissions the panel uses. Make the matching registry key available if the backup contains saved credentials.
4. Set the compatible image in the stack’s Compose settings and redeploy with one panel replica pinned to the node holding the volume. Verify that you can sign in and see the restored panel data.

## Panel update and roll back

Open **Settings → Updates** as an administrator. On a release build with update checks enabled, select **Check now** to refresh the available versions. Expand a version under **Release notes** to read its formatted changelog. Select the **Update to** button for the available version. The panel verifies the image, backs up the database and restarts on the new release. When the panel and agents use the same image repository, both use the same verified digest.

**Last update** shows the latest self-update and its Swarm rollout status. Expand **Database backup** to see the path of the pre-update database copy. When **Roll back** is available, select it to return the panel and agents to the images from before the latest update. If Swarm rolls the service back, check whether the database needs restoring before retrying. A rollback leaves the database as it is, and the Updates page warns when the database schema is newer than the running panel supports. If a migration ran, follow [Backup and restore](#backup-and-restore) to restore the pre-update copy.

After a successful self-update, the panel keeps the current rollback copy and the two most recent older copies from confirmed updates. It prunes older copies it created in the `<database>.update-backups` directory. Backups made by earlier panel versions next to the database can be reviewed and removed manually.

### Manual update

When an update is available, expand **Manual update** for the SQLite backup command and an installer command pinned to the target release. For installer-managed deployments, run the command on the Swarm manager. When the panel knows the installation mode, the command includes the applicable stack name, HTTP port and configuration directory. If you installed the panel by hand, update the image in your stack file.

To update a stack managed outside the panel, change the image tag for the panel and agents in that stack’s Compose and redeploy it. **Settings → Updates** changes the running services and can rewrite the installer-managed Compose when `PANEL_STACK_FILE` is mounted. It cannot rewrite the Compose stored in Portainer.

When upgrading across a change to the internal token format, redeploy the whole panel stack on the same version, including the agents and firewall. Mixed versions can fail to authenticate during the rollout. The upgrade to signed panel-to-agent requests also changes the encryption key for registry probes, which can fail during rollout. Re-running the installer for this upgrade replaces the shared secret in worker service configurations with dedicated credentials. After upgrading an installer-managed cluster, delete `/etc/modularnost/secret` (or `$PANEL_CONFIG/secret`) and re-run the installer to rotate the master secret. Modules receive their new tokens on the next manifest fetch.

## Troubleshooting

### Module missing from the menu

Allow a discovery refresh, then open **Modules → Installed**. If the module is listed with an error, check the error and use **View service logs**. If the module is absent, check its [service labels](modules.md#service-labels). Make sure a replica is running, the service shares the panel’s overlay, and the panel can reach its `GET /manifest` endpoint on the configured port. A module appears in the menu only if it has a navigation contribution available to your role.

### Firewall status unknown

In **Nodes**, **unknown** means the panel has received no firewall report for the node in the last three minutes. That can be expected when the panel firewall is disabled or was never installed. If it should be running, check the firewall service’s task and logs for that node, and check that its configured `PANEL_CORE_URL` is reachable from the node. A stopped firewall service can leave its last rules in the kernel.

### Deploy failed

Read the error in **Deploys** or the service’s **Deploys** tab. For a Docker or registry error, also check the panel logs. If Swarm accepted the deploy but replicas fail to start, inspect the service’s task status and **Logs**. For image pull failures, check the image reference, the selected [registry credential](#private-registry-images), and registry connectivity from the node running the task.
