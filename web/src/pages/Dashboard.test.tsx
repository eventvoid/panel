import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router";
import { expect, test } from "vitest";
import type { Service } from "../api/generated";
import { Dashboard } from "./Dashboard";

test("Overview marks completed migrations and alerts on unsuccessful ones", () => {
  const client = new QueryClient();
  const migration: Service = {
    id: "successful", name: "successful_migration", image: "migration:v1",
    mode: "replicated", desired: 1, running: 0, healthy: false, completed: true,
  };
  client.setQueryData(["services"], [
    migration,
    { ...migration, id: "failed", name: "failed_migration", completed: undefined },
  ]);

  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter><Dashboard /></MemoryRouter>
    </QueryClientProvider>,
  );
  expect(html).toContain('class="chip ok">Completed</span>');
  expect(html).toContain('class="chip bad">0 / 1 replicas</span>');
  expect(html).toContain('aria-label="Logs for failed_migration"');
  expect(html).not.toContain('aria-label="Logs for successful_migration"');
});
