import { useQuery } from "@tanstack/react-query";
import { api, call } from "./api/client";
import type { InstallSettings } from "./api/generated";

export function updateInProgress(state: string | undefined) {
  return state === "requested" || state === "updating" || state === "rolling_back";
}

export function schemaIsNewer(status: { schema_version: number; binary_schema_version: number }) {
  return status.schema_version > status.binary_schema_version;
}

export function useUpdates(enabled: boolean, watch = false) {
  return useQuery({
    queryKey: ["updates"],
    queryFn: () => call(api.getUpdates()),
    // The server caches release checks. Poll faster for a watched update with an active or unknown state.
    refetchInterval: ({ state }) => {
      const update = state.data?.last_update?.state;
      if (watch && updateInProgress(update)) return 3000;
      return watch && update === "unknown" ? 15_000 : 5 * 60_000;
    },
    enabled,
  });
}

export const backupCommand = [
  'docker volume inspect panel_panel-data >/dev/null &&',
  'backup_dir=$(mktemp -d "$PWD/panel-backup.XXXXXXXX") &&',
  'docker run --rm \\',
  '  --mount type=volume,source=panel_panel-data,target=/data,readonly \\',
  '  --mount "type=bind,source=$backup_dir,target=/backup" \\',
  "  alpine:3.22 sh -ec 'apk add --no-cache sqlite >/dev/null",
  '    sqlite3 -batch -bail -readonly /data/modularnost.db ".backup /backup/modularnost.db"\' &&',
  'printf "Backup saved to %s/modularnost.db\\n" "$backup_dir"',
].join("\n");

function shellQuote(value: string): string {
  if (value && !/[^a-zA-Z0-9_./-]/.test(value)) return value;
  return `'${value.replaceAll("'", "'\\''")}'`;
}

export function installCommand(tag: string, { mode, stack, port, config }: InstallSettings): string {
  const env = [`PANEL_VERSION=${shellQuote(tag.replace(/^v/, ""))}`];
  if (mode === "standalone" || mode === "existing-swarm") {
    if (mode === "existing-swarm") env.push("PANEL_INSTALL_MODE=existing-swarm");
    if (stack && stack !== "panel") env.push(`PANEL_STACK=${shellQuote(stack)}`);
    if (mode === "existing-swarm" && port && port !== "8080") env.push(`PANEL_PORT=${shellQuote(port)}`);
    if (config) env.push(`PANEL_CONFIG=${shellQuote(config)}`);
  }
  return `curl -fsSL https://raw.githubusercontent.com/modularnost/panel/main/scripts/install.sh | ${env.join(" ")} sh`;
}

// usePanelVersion is the running version, which /healthz states without a
// sign-in; it only changes with a restart, and the page reloads after one.
export function usePanelVersion() {
  return useQuery({
    queryKey: ["version"],
    queryFn: async () => healthzVersion(await (await fetch("/healthz")).text()),
    staleTime: Infinity,
  });
}

// healthzVersion reads the version out of /healthz ("ok v0.2.0").
export function healthzVersion(body: string): string {
  return body.trim().replace(/^ok\s+/, "");
}
