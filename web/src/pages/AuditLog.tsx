import { useInfiniteQuery } from "@tanstack/react-query";
import { Navigate } from "react-router";
import { api, call, retryableQueryError } from "../api/client";
import { atLeast, useMe } from "../auth";
import { Button } from "../components/Button";
import { Chip } from "../components/Chip";
import { RefreshWarning } from "../components/RefreshWarning";
import { Table } from "../components/Table";
import { formatTime } from "../format";

const PAGE_SIZE = 100;

export function AuditLog() {
  const isAdmin = atLeast(useMe().data?.role, "admin");
  const audit = useInfiniteQuery({
    queryKey: ["audit"],
    enabled: isAdmin,
    initialPageParam: 0,
    queryFn: ({ pageParam }) => call(api.listAuditEvents({ limit: PAGE_SIZE, before_id: pageParam || undefined })),
    getNextPageParam: (lastPage) => lastPage.length === PAGE_SIZE ? lastPage.at(-1)?.id : undefined,
  });

  if (!isAdmin) return <Navigate to="/settings" replace />;
  if (audit.isPending) return <p role="status">Loading…</p>;
  if (audit.isError && (audit.data === undefined || !retryableQueryError(audit.error))) {
    return <p className="error">{audit.error.message}</p>;
  }

  const events = audit.data.pages.flat();
  return (
    <>
      <h1>Audit log</h1>
      <RefreshWarning error={audit.error} />
      {events.length === 0 ? <p>No audit events yet.</p> : (
        <Table scrollLabel="Audit log">
          <thead>
            <tr>
              <th scope="col">Time</th>
              <th scope="col">Actor</th>
              <th scope="col">Action</th>
              <th scope="col">Target</th>
              <th scope="col">Status</th>
            </tr>
          </thead>
          <tbody>
            {events.map((event) => (
              <tr key={event.id}>
                <td><time dateTime={event.at}>{formatTime(event.at)}</time></td>
                <td>{event.actor}</td>
                <td className="mono">{event.method} {event.route}</td>
                <td className="mono">{event.target}</td>
                <td><Chip tone={event.status >= 400 ? "bad" : event.status < 300 ? "ok" : ""}>{event.status}</Chip></td>
              </tr>
            ))}
          </tbody>
        </Table>
      )}
      {audit.hasNextPage && (
        <Button variant="outlined" disabled={audit.isFetching} onClick={() => void audit.fetchNextPage()}>
          {audit.isFetchingNextPage ? "Loading…" : "Load more"}
        </Button>
      )}
    </>
  );
}
