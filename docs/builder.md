# Builder

## Builder registry

An administrator can provision the registry and its pull proxy for an approved Builder stack before deploying Builder. Configure encrypted registry credentials on the panel. Choose a dedicated Swarm overlay for build traffic and a separate private overlay for the pull route. Provisioning creates missing overlays. Supply the Builder bundle's external TLS and bcrypt-user secrets using the [Builder installation guide](https://github.com/modularnost/builder_module/blob/main/docs/install.md). The panel installs the bundled mTLS registry and the TLS pull proxy. Both stay on the original manager, and the registry uses the named volume `modularnost-builder-registry_data`.

Use `PUT /api/v1/module-catalog/builder/registry` with the catalog `version` and `revision`, the exact pull `endpoint` (host with optional port), and the `build_network` and `pull_network` names. For Traefik's Swarm provider, supply the private `pull_entrypoint` and the panel configures an SNI route with TLS passthrough. With an external router, configure TCP passthrough to `builder-registry-pull:443` on the pull network. Set up private DNS to reach the chosen router. The registry and proxy publish no host ports. Install the pull CA for the exact endpoint on each eligible Docker daemon if its certificate uses a private CA.

Seed a small, prebuilt image through the internal mTLS registry. Use `POST /api/v1/module-catalog/builder/registry/verify` with the same fields plus the `worker` node ID, the digest-pinned `probe_image` on that endpoint, and `username` and `token`. Choose a clean active worker with a panel agent for the first check. Repeat the check on eligible workers to confirm their routing and trust. The worker must see an authentication failure without a credential and success with it. Only then does the panel save the encrypted pull credential for the exact endpoint. Retry provisioning with the original inputs after a failed attempt. A retry preserves existing services and registry data.

## Install Builder from the catalog

Use **Modules → Catalog → Set up Builder**. Review the version and permissions, choose separate build and pull overlays, and set up private DNS and worker TLS trust as described under [Builder registry](#builder-registry). The panel provisions missing overlays. The worker's dedicated build overlay allows internet egress for base image pulls.

Prepare the registry secrets and the BuildKit client and server secrets described in the Builder bundle's worker recipe and installation guide. You can upload a JSON object mapping Swarm secret names to their PEM or bcrypt-user file contents. Omit entries to use existing Swarm secrets. Use the same inputs when retrying. The panel retains the registry and BuildKit cache volumes.

**Verify and install** starts the isolated BuildKit service on its storage node, builds and pushes a probe, and verifies an authenticated pull from the selected Swarm worker. It saves the encrypted registry credential, deploys Builder, waits for the approved manifest, and checks Builder's mTLS connection to BuildKit.
