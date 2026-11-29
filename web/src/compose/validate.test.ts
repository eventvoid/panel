import { describe, expect, it } from "vitest";
import { validateCompose } from "./validate";

describe("Compose diagnostics", () => {
  it("accepts a Compose file with comments and a merged service", () => {
    expect(validateCompose("x-web: &defaults\n  image: nginx\nservices:\n  web:\n    <<: *defaults # shared\n")).toEqual([]);
  });

  it.each([
    ["duplicate YAML key", "services:\n  web:\n    image: nginx\n    image: redis", "yaml", 4, 5, "must be unique"],
    ["unknown root key", "services: {}\nservicess: {}", "schema", 2, 1, 'Unknown property "servicess"'],
    ["unknown service key", "services:\n  web:\n    imagee: nginx", "schema", 3, 5, 'Unknown property "imagee"'],
    ["escaped key", 'services:\n  "bad /~%": {}', "schema", 2, 3, 'Unknown property "bad /~%"'],
    ["wrong value type", "services:\n  web:\n    deploy:\n      replicas: true", "schema", 4, 17, 'type "boolean"'],
    ["wrong sequence item type", "services:\n  web:\n    ports:\n      - target: []", "schema", 4, 17, 'type "array"'],
    ["invalid merged value", "x-web: &defaults\n  image: []\nservices:\n  web:\n    <<: *defaults", "schema", 5, 5, 'type "array"'],
  ])("locates a %s", (_, text, source, line, column, message) => {
    expect(validateCompose(text)).toContainEqual(expect.objectContaining({
      source, line, column, message: expect.stringContaining(message),
    }));
  });

  it("reports independent issues without repeating schema wrapper errors", () => {
    const diagnostics = validateCompose("services:\n  web:\n    image: []\n    tty: []\n    imagee: nginx");
    expect(diagnostics.map(({ line, column }) => [line, column])).toEqual([[3, 12], [4, 10], [5, 5]]);
  });
});
