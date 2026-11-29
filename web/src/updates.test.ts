import { describe, expect, it } from "vitest";
import { healthzVersion, installCommand } from "./updates";

describe("installCommand", () => {
  it.each([
    {
      name: "standalone defaults",
      install: { mode: "standalone", stack: "panel", port: "", config: "" },
      extra: "",
    },
    {
      name: "existing Swarm with custom stack and port",
      tag: "0.2.0",
      install: { mode: "existing-swarm", stack: "ops", port: "9090", config: "" },
      extra: " PANEL_INSTALL_MODE=existing-swarm PANEL_STACK=ops PANEL_PORT=9090",
    },
    {
      name: "existing Swarm defaults",
      install: { mode: "existing-swarm", stack: "panel", port: "8080", config: "" },
      extra: " PANEL_INSTALL_MODE=existing-swarm",
    },
    {
      name: "standalone with custom settings",
      install: { mode: "standalone", stack: "ops", port: "9090", config: "/srv/panel's $data" },
      extra: " PANEL_STACK=ops PANEL_CONFIG='/srv/panel'\\''s $data'",
    },
    {
      name: "unknown mode",
      install: { mode: "", stack: "manual", port: "", config: "" },
      extra: "",
    },
  ])("uses the installation settings for $name", ({ tag = "v0.2.0", install, extra }) => {
    expect(installCommand(tag, install)).toBe(
      `curl -fsSL https://raw.githubusercontent.com/modularnost/panel/main/scripts/install.sh | PANEL_VERSION=0.2.0${extra} sh`,
    );
  });
});

describe("healthzVersion", () => {
  it("reads the version after ok", () => {
    expect(healthzVersion("ok v0.2.0\n")).toBe("v0.2.0");
    expect(healthzVersion("ok v0.1.0-4-gabc1234")).toBe("v0.1.0-4-gabc1234");
  });
});
