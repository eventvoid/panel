import { describe, expect, it } from "vitest";
import { healthzVersion, installCommand, schemaIsNewer } from "./updates";

describe("schemaIsNewer", () => {
  it.each([
    { schema_version: 15, binary_schema_version: 14, warn: true },
    { schema_version: 14, binary_schema_version: 14, warn: false },
    { schema_version: 13, binary_schema_version: 14, warn: false },
  ])("warns $warn for database schema $schema_version and binary $binary_schema_version", ({ warn, ...status }) => {
    expect(schemaIsNewer(status)).toBe(warn);
  });
});

describe("installCommand", () => {
  it("passes the image tag, which has no leading v", () => {
    expect(installCommand("v0.2.0")).toContain("PANEL_VERSION=0.2.0 sh");
    expect(installCommand("0.2.0")).toContain("PANEL_VERSION=0.2.0 sh");
  });
});

describe("healthzVersion", () => {
  it("reads the version after ok", () => {
    expect(healthzVersion("ok v0.2.0\n")).toBe("v0.2.0");
    expect(healthzVersion("ok v0.1.0-4-gabc1234")).toBe("v0.1.0-4-gabc1234");
  });
});
