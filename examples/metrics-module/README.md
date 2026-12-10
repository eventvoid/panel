# Metrics module

Metrics demonstrates how to sample CPU and memory usage and render it in the panel. Viewers can open **Metrics** from the menu for a live snapshot across replicas, or from **More → Metrics** on a service page for charts with up to ten minutes of in-memory history. The module samples every five seconds and tells the panel when the pages have changed.

## Permissions

- `stats:read` reads per-replica CPU and memory through `GET /internal/stats` for the snapshot and charts.

## Build and run

Run these commands from this directory on a Swarm manager. Set `PANEL_NETWORK` to the panel's overlay network. The installer uses `modularnost` by default. If the module can run on another node, use a registry image available to every eligible node in both commands and push it before creating the service.

```sh
docker build -t metrics-module:latest .
docker service create --name metrics_module \
  --network "$PANEL_NETWORK" \
  --label panel.module=true \
  --label panel.module.name=metrics \
  --label panel.module.version=0.2.0 \
  --env PANEL_CORE_URL="${PANEL_CORE_URL:-http://panel:8080}" \
  metrics-module:latest
```

After discovery, open **Modules → Installed** as an administrator and select **Approve** for this module. Then open **Metrics** in the panel. See the [module guide](../../docs/modules.md) for discovery and the HTTP contract.

## Environment variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `PANEL_CORE_URL` | `http://panel:8080` | Panel URL reachable from the module over the overlay network. |
| `PANEL_MODULE_NAME` | `metrics` | Module name used to accept credentials during discovery. Set it to the value of `panel.module.name` when using a different label value. |
| `ADDR` | `:8080` | HTTP listen address. If you change the port, set the `panel.module.port` service label to match. |
