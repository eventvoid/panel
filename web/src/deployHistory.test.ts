import { expect, test } from "vitest";
import { mergeDeploys, nextDeployCursor } from "./deployHistory";

test.each([
  { ids: [8, 6, 4], limit: 3, want: 4 },
  { ids: [8, 6], limit: 3, want: undefined },
  { ids: [], limit: 3, want: undefined },
])("uses the oldest ID as the cursor only after a full page ($ids)", ({ ids, limit, want }) => {
  expect(nextDeployCursor(ids.map((id) => ({ id })), limit)).toBe(want);
});

test("keeps loaded rows and uses refreshed values for overlapping deploys", () => {
  const fresh = [{ id: 9, status: "pending" }, { id: 8, status: "success" }];
  const loaded = [{ id: 8, status: "pending" }, { id: 7, status: "success" }, { id: 2, status: "failed" }];
  expect(mergeDeploys(fresh, loaded)).toEqual([...fresh, ...loaded.slice(1)]);
});
