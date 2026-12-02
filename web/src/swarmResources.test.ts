import { describe, expect, it, vi } from "vitest";
import { setResourceReferences } from "./swarmResources";

const configMessages = {
  unavailable: "The replacement is no longer available.",
  replaced: "Replaced",
  detached: "Config detached.",
};
const secretMessages = {
  unavailable: "The replacement secret is no longer available.",
  replaced: "Rotated",
  detached: "Secret detached.",
};

describe("setResourceReferences", () => {
  it.each([
    { messages: configMessages, replacement: "next", targets: ["/app.conf"], summary: "Replaced 1 attachment." },
    { messages: configMessages, replacement: "next", targets: ["/app.conf", "/other.conf"], summary: "Replaced 2 attachments." },
    { messages: configMessages, replacement: undefined, targets: ["/app.conf"], summary: "Config detached." },
    { messages: secretMessages, replacement: "next", targets: ["key"], summary: "Rotated 1 attachment." },
    { messages: secretMessages, replacement: undefined, targets: ["key"], summary: "Secret detached." },
  ])("returns $summary", async ({ messages, replacement, targets, summary }) => {
    const refs = targets.map((target) => ({ service: "app", target }));
    const update = vi.fn(async () => {});
    await expect(setResourceReferences(refs, {
      id: "current", replacement,
      listResources: async () => [{ id: "current", attachments: refs }, { id: "next", attachments: [] }],
      listServices: async () => [{ id: "app-id", name: "app" }],
      update, messages,
    })).resolves.toBe(summary);
    expect(update.mock.calls).toEqual(targets.map((target) => ["app-id", target, replacement]));
  });

  it.each([configMessages, secretMessages])("reports '$unavailable' before updating any service", async (messages) => {
    const ref = { service: "app", target: "/app.conf" };
    const update = vi.fn(async () => {});
    await expect(setResourceReferences([ref], {
      id: "current", replacement: "missing",
      listResources: async () => [{ id: "current", attachments: [ref] }],
      listServices: async () => [{ id: "app-id", name: "app" }],
      update, messages,
    })).rejects.toThrow(new Error(messages.unavailable));
    expect(update).not.toHaveBeenCalled();
  });

  it("uses fresh state and continues after a service update fails", async () => {
    const rejected = { service: "rejected", target: "/run/secrets/key" };
    const valid = { service: "app", target: "/run/secrets/key" };
    const stale = { service: "app", target: "/run/secrets/stale" };
    const missing = { service: "missing", target: "/run/secrets/key" };
    const stacked = { service: "stacked", target: "/run/secrets/key" };
    const invalid = { service: "app", target: "/etc/key" };
    const update = vi.fn(async (serviceID: string) => {
      if (serviceID === "rejected-id") throw new Error("Update failed.");
    });
    await expect(setResourceReferences([rejected, stale, missing, stacked, invalid, valid], {
      id: "current", replacement: "next",
      listResources: async () => [
        { id: "current", attachments: [rejected, missing, stacked, invalid, valid] },
        { id: "next", attachments: [stale] },
      ],
      listServices: async () => [
        { id: "rejected-id", name: "rejected" },
        { id: "stacked-id", name: "stacked", stack: "demo" },
        { id: "app-id", name: "app", stack: "" },
      ],
      mapTarget: (target) => target.startsWith("/run/secrets/") ? target.slice("/run/secrets/".length) : undefined,
      update, messages: secretMessages,
    })).rejects.toThrow(new Error(
      "Updated 1 of 6 attachments. Could not update rejected (/run/secrets/key), app (/run/secrets/stale), missing (/run/secrets/key), stacked (/run/secrets/key), app (/etc/key).",
    ));
    expect(update.mock.calls).toEqual([["rejected-id", "key", "next"], ["app-id", "key", "next"]]);
  });
});
