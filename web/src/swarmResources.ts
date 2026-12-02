import type { Service } from "./api/generated";

export const resourceNamePattern = "[A-Za-z0-9][A-Za-z0-9_.\\-]{0,62}";
export const resourceMaxBytes = 500 * 1024;

type Attachment = { service: string; target: string };

export function attachmentKey(ref: Attachment): string {
  return JSON.stringify([ref.service, ref.target]);
}

export function isStandaloneService(service?: Pick<Service, "stack">): boolean {
  return !!service && !service.stack;
}

export async function setResourceReferences(refs: Attachment[], {
  id, replacement, listResources, listServices, update,
  mapTarget = (target) => target, messages,
}: {
  id: string;
  replacement?: string;
  listResources: () => Promise<{ id: string; attachments: Attachment[] }[]>;
  listServices: () => Promise<Pick<Service, "id" | "name" | "stack">[]>;
  update: (serviceID: string, target: string, resource?: string) => Promise<unknown>;
  mapTarget?: (target: string) => string | undefined;
  messages: { unavailable: string; replaced: string; detached: string };
}): Promise<string> {
  const [rows, services] = await Promise.all([listResources(), listServices()]);
  if (replacement && !rows.some((row) => row.id === replacement)) throw new Error(messages.unavailable);
  const current = rows.find((row) => row.id === id);
  const byName = new Map(services.map((service) => [service.name, service]));
  const failed: string[] = [];
  for (const ref of refs) {
    const target = mapTarget(ref.target);
    const service = byName.get(ref.service);
    try {
      if (target === undefined || !service || service.stack || !current?.attachments.some((candidate) => attachmentKey(candidate) === attachmentKey(ref))) {
        throw new Error("Attachment changed.");
      }
      await update(service.id, target, replacement);
    } catch {
      failed.push(`${ref.service} (${ref.target})`);
    }
  }
  const updated = refs.length - failed.length;
  if (failed.length) throw new Error(`Updated ${updated} of ${refs.length} attachments. Could not update ${failed.join(", ")}.`);
  return replacement ? `${messages.replaced} ${updated} ${updated === 1 ? "attachment" : "attachments"}.` : messages.detached;
}

export function encodeResourceData(bytes: Uint8Array): string {
  let binary = "";
  for (let offset = 0; offset < bytes.length; offset += 8192) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + 8192));
  }
  return btoa(binary);
}

// The generator maps format: byte to Blob, but the JSON wire value is base64.
export function resourceJSONBytes(bytes: Uint8Array): Blob {
  return encodeResourceData(bytes) as unknown as Blob;
}
