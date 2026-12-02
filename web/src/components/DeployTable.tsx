import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import type { Deploy } from "../api/generated";
import { mergeDeploys, nextDeployCursor } from "../deployHistory";
import { formatTime, shortDigest } from "../format";
import { Button } from "./Button";
import { Chip, type Tone } from "./Chip";
import { Table } from "./Table";

const STATUS_TONE: Record<string, Tone> = { success: "ok", failed: "bad", pending: "" };

type History = { firstPage: Deploy[]; rows: Deploy[]; beforeID?: number };

export function DeployTable({ deploys, limit, loadOlder }: {
  deploys: Deploy[];
  limit: number;
  loadOlder: (beforeID: number) => Promise<Deploy[]>;
}) {
  const [history, setHistory] = useState<History>();
  // New deploys can push visible rows out of the polled page while browsing.
  if (history && history.firstPage !== deploys) {
    setHistory({ ...history, firstPage: deploys, rows: mergeDeploys(deploys, history.rows) });
  }
  const rows = history?.rows ?? deploys;
  const beforeID = history ? history.beforeID : nextDeployCursor(deploys, limit);
  const older = useMutation({
    mutationFn: loadOlder,
    onSuccess: (page) => {
      setHistory((previous) => previous && {
        ...previous,
        rows: mergeDeploys(previous.rows, page),
        beforeID: nextDeployCursor(page, limit),
      });
    },
  });

  function loadMore() {
    if (beforeID === undefined || older.isPending) return;
    setHistory((previous) => previous ?? { firstPage: deploys, rows: deploys, beforeID });
    older.mutate(beforeID);
  }

  if (rows.length === 0) return <p>No deploys yet.</p>;

  const table = (
    <Table>
      <thead>
        <tr>
          <th>When</th>
          <th>Target</th>
          <th>Source</th>
          <th>By</th>
          <th>Status</th>
          <th>Image</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((d) => (
          <tr key={d.id}>
            <td>{formatTime(d.started_at)}</td>
            <td>
              {d.service || d.stack}
              {d.service && d.stack ? <span className="muted"> · {d.stack}</span> : null}
            </td>
            <td>{d.source}</td>
            <td>{d.triggered_by ?? ""}</td>
            <td>
              <Chip tone={STATUS_TONE[d.status] ?? ""}>{d.status}</Chip>
              {d.error ? <div className="error">{d.error}</div> : null}
            </td>
            <td className="mono">
              {d.old_digest || d.new_digest ? `${shortDigest(d.old_digest)} → ${shortDigest(d.new_digest)}` : ""}
            </td>
          </tr>
        ))}
      </tbody>
    </Table>
  );

  return (
    <>
      {table}
      {older.isError && <p className="error" role="alert">{older.error.message}</p>}
      {beforeID !== undefined && (
        <Button type="button" variant="tonal" disabled={older.isPending} onClick={loadMore}>
          Load more
        </Button>
      )}
    </>
  );
}
