// @vitest-environment happy-dom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { DialogsProvider } from "../components/Dialogs";
import { UiPage } from "./UiPage";
import type { Block } from "./document";

vi.mock("../api/client", () => ({
  api: { getModulePage: vi.fn(), runModuleAction: vi.fn() },
  call: (request: Promise<unknown>) => request,
  retryableQueryError: () => false,
}));

const getModulePage = vi.mocked(api.getModulePage);
const runModuleAction = vi.mocked(api.runModuleAction);
const hasElementInternals = "attachInternals" in HTMLElement.prototype;
let container: HTMLDivElement;
let root: Root;
let queryClient: QueryClient;

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("EventSource", class extends EventTarget {
    close() {}
  });
  // Happy DOM lacks the ElementInternals hooks Material Web uses for form controls.
  if (!hasElementInternals) {
    Object.defineProperty(HTMLElement.prototype, "attachInternals", {
      configurable: true,
      value: () => ({ setFormValue() {}, setValidity() {} }),
    });
  }
  getModulePage.mockReset();
  runModuleAction.mockReset().mockResolvedValue({ message: "Action complete." });
  queryClient = new QueryClient();
  container = document.body.appendChild(document.createElement("div"));
  root = createRoot(container);
});

afterEach(async () => {
  await act(async () => root.unmount());
  queryClient.clear();
  container.remove();
  if (!hasElementInternals) Reflect.deleteProperty(HTMLElement.prototype, "attachInternals");
  vi.unstubAllGlobals();
});

async function renderPage(blocks: Block[]) {
  getModulePage.mockResolvedValue({ ui: 1, blocks });
  await act(async () => {
    root.render(
      <MemoryRouter>
        <QueryClientProvider client={queryClient}>
          <DialogsProvider>
            <UiPage module="metrics" path="/overview" />
          </DialogsProvider>
        </QueryClientProvider>
      </MemoryRouter>,
    );
  });
  // React Query delivers its observer notifications on a timer.
  await act(async () => {
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  });
}

function element<T extends Element>(parent: ParentNode, selector: string): T {
  const found = parent.querySelector<T>(selector);
  if (!found) throw new Error(`Missing element matching ${selector}`);
  return found;
}

it("renders text, stats, facts, and table content as literal text", async () => {
  const script = "<script>window.moduleRan = true</script>";
  await renderPage([
    { type: "text", text: script },
    { type: "stat", label: "<em>Health</em>", value: "<em>Ready</em>" },
    { type: "facts", items: [{ label: "<em>Region</em>", value: "<em>West</em>" }] },
    { type: "table", columns: [{ key: "name", title: "<em>Service</em>" }], rows: [{ name: "<em>worker</em>" }] },
  ]);

  expect(container.querySelector("p")?.textContent).toBe(script);
  expect(container.querySelector(".stat-label")?.textContent).toBe("<em>Health</em>");
  expect(container.querySelector(".stat-value")?.textContent).toBe("<em>Ready</em>");
  expect(container.querySelector("dt")?.textContent).toBe("<em>Region</em>");
  expect(container.querySelector("dd")?.textContent).toBe("<em>West</em>");
  expect(container.querySelector("th")?.textContent).toBe("<em>Service</em>");
  expect(container.querySelector("td")?.textContent).toBe("<em>worker</em>");
  expect(container.querySelector("script, em")).toBeNull();
});

it("renders only HTTPS URLs and in-panel paths as links", async () => {
  await renderPage([
    { type: "link", text: "Script", href: { url: "javascript:alert(1)" } },
    { type: "link", text: "Insecure site", href: { url: "http://example.com/help" } },
    { type: "link", text: "Secure site", href: { url: "https://example.com/help" } },
    { type: "link", text: "History", href: { path: "/history?range=24h" } },
  ]);

  expect(container.textContent).toContain("Script");
  expect(container.textContent).toContain("Insecure site");
  expect(Array.from(container.querySelectorAll("a"), (link) => [link.textContent, link.getAttribute("href")])).toEqual([
    ["Secure site", "https://example.com/help"],
    ["History", "/module/metrics/history?range=24h"],
  ]);
});

it("posts a button action only after the panel dialog is confirmed", async () => {
  await renderPage([
    { type: "button", label: "Clear history", confirm: "Clear this module's history?", action: "/action/clear", values: { range: "24h" } },
  ]);

  const button = element<HTMLButtonElement>(container, "button");
  await act(async () => button.click());

  const dialog = element(container, "md-dialog[open]");
  expect(dialog.querySelector('[slot="headline"]')?.textContent).toBe("Clear this module's history?");
  expect(runModuleAction).not.toHaveBeenCalled();

  const cancel = element<HTMLButtonElement>(dialog, 'button[type="button"]');
  expect(cancel.textContent).toBe("Cancel");
  await act(async () => cancel.click());
  expect(container.querySelector("md-dialog")).toBeNull();
  expect(runModuleAction).not.toHaveBeenCalled();

  await act(async () => button.click());
  const confirm = element<HTMLButtonElement>(container, 'md-dialog[open] button[form="dialog-form"]');
  expect(confirm.textContent).toBe("Clear history");
  await act(async () => confirm.click());

  expect(runModuleAction).toHaveBeenCalledExactlyOnceWith("metrics", {
    page: "/overview", action: "/action/clear", values: { range: "24h" },
  });
});

it("submits edited fields and untouched defaults from a form", async () => {
  await renderPage([
    {
      type: "form",
      action: "/action/save",
      submit: "Save settings",
      fields: [
        { type: "text", name: "tag", label: "Tag", value: "v1" },
        { type: "select", name: "range", label: "Range", options: [{ value: "1h" }, { value: "24h" }] },
        { type: "switch", name: "enabled", label: "Enabled", value: false },
      ],
    },
  ]);

  const tag = element<HTMLElement & { value: string }>(container, "md-outlined-text-field");
  const enabled = element<HTMLElement & { selected: boolean }>(container, "md-switch");
  await act(async () => {
    tag.value = "v2";
    tag.dispatchEvent(new Event("input", { bubbles: true }));
    enabled.selected = true;
    enabled.dispatchEvent(new Event("change", { bubbles: true }));
  });

  const submit = element<HTMLButtonElement>(container, "form button");
  expect(submit.textContent).toBe("Save settings");
  await act(async () => submit.click());

  expect(runModuleAction).toHaveBeenCalledExactlyOnceWith("metrics", {
    page: "/overview", action: "/action/save", values: { tag: "v2", range: "1h", enabled: "true" },
  });
});

it("shows an unsupported block and keeps rendering the rest of the document", async () => {
  await renderPage([
    { type: "text", text: "Before the unknown block" },
    { type: "future_widget" },
    { type: "text", text: "After the unknown block" },
  ]);

  expect(Array.from(container.querySelectorAll("p"), (p) => p.textContent)).toEqual([
    "Before the unknown block",
    "This page has a block this panel does not know: future_widget.",
    "After the unknown block",
  ]);
});
