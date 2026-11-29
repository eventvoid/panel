import { describe, expect, it } from "vitest";
import { completeCompose } from "./schema";

function complete(marked: string) {
  const pos = marked.indexOf("¦");
  return completeCompose(marked.replace("¦", ""), pos);
}

describe("Compose completions", () => {
  it.each([
    ["¦", ["services", "networks", "volumes", "configs", "secrets", "name"]],
    ["services:\n  web:\n    ¦", ["image", "deploy", "environment"]],
    ["services:\n  'my-web':\n    im¦", ["image"]],
    ["services:\n  web:\n    image: nginx\n    deploy:\n      mode: replicated\n    ¦", ["environment"]],
    ["services: {web: {image: nginx, ¦}}", ["deploy"]],
    ["services:\n  web:\n    ports:\n      - ¦", ["target", "published"]],
    ["services:\n  web:\n    ports:\n      - target: 80\n        ¦", ["published"]],
    ["services:\n  web:\n    deploy:\n      update_config:\n        order: ¦", ["start-first", "stop-first"]],
    ["services:\n  web:\n    tty:¦", ["true", "false"]],
    ["services:\n  web:\n    volumes:\n      - type: ¦", ["bind", "volume"]],
  ])("completes at the cursor in %j", (text, labels) => {
    expect(complete(text)?.options.map(({ label }) => label)).toEqual(expect.arrayContaining(labels));
  });

  it("replaces the entire key and preserves its separator", () => {
    const text = "services:\n  web:\n    ima¦ge:  nginx # keep";
    const result = complete(text)!;
    const source = text.replace("¦", "");
    const option = result.options.find(({ label }) => label === "image")!;
    expect(source.slice(0, result.from) + option.apply + source.slice(result.to)).toBe(source);
  });

  it("inserts a separator after a new key", () => {
    expect(complete("services:\n  web:\n    im¦")?.options).toContainEqual({
      label: "image", apply: "image: ", type: "property",
    });
  });

  it.each([
    "# servi¦",
    "services:\n  web:\n    command: |\n      image¦",
    "services:\n  web:\n    image: ngi¦nx",
  ])("leaves comments and unrelated values alone in %j", (text) => {
    expect(complete(text)).toBeNull();
  });
});
