import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate } from "react-router";
import { api, call } from "../../api/client";
import { atLeast, useMe } from "../../auth";
import { formatBytes, memoryUse, shortDigest } from "../../format";
import { useService } from "./Layout";
import { Banner } from "../../components/Banner";
import { Button } from "../../components/Button";
import { useDialogs } from "../../components/Dialogs";
import { Table } from "../../components/Table";
import { ActivityTime } from "../../components/ActivityTime";

export function Overview() {
  const s = useService();
  const me = useMe();
  const queryClient = useQueryClient();
  const navigate = useNavigate();

  const stats = useQuery({
    queryKey: ["stats", s.name],
    queryFn: () => call(api.listStats({ service: s.name })),
    refetchInterval: 10_000,
  });

  const { confirm } = useDialogs();
  const redeploy = useMutation({
    mutationFn: () => call(api.redeployService(s.id)),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["service", s.id] });
      queryClient.invalidateQueries({ queryKey: ["services"] });
      queryClient.invalidateQueries({ queryKey: ["deploys"] });
    },
  });
  const remove = useMutation({
    mutationFn: () => call(api.deleteService(s.id)),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["services"] });
      navigate("/services", { replace: true });
    },
  });

  const confirmRemove = async () => {
    const ok = await confirm({
      title: `Remove ${s.name}?`,
      message: "Its replicas are stopped and the service is gone.",
      action: "Remove",
      danger: true,
    });
    if (ok) remove.mutate();
  };

  return (
    <>
      <dl className="facts">
        <dt>Stack</dt>
        <dd>{s.stack || "none"}</dd>
        <dt>Image</dt>
        <dd className="mono">{s.image}</dd>
        <dt>Digest</dt>
        <dd className="mono">{shortDigest(s.digest) || "not pinned"}</dd>
        <dt>Mode</dt>
        <dd>{s.mode}</dd>
        <dt>Last deploy</dt>
        <dd><ActivityTime value={s.last_deploy_at} /></dd>
        <dt>Swarm updated</dt>
        <dd><ActivityTime value={s.swarm_updated_at} /></dd>
      </dl>

      <div className="actions">
        {atLeast(me.data?.role, "operator") && (
          <Button onClick={() => redeploy.mutate()} disabled={redeploy.isPending}>
            {redeploy.isPending ? "Redeploying…" : "Redeploy"}
          </Button>
        )}
        {atLeast(me.data?.role, "admin") && (
          <Button variant="danger" onClick={confirmRemove} disabled={remove.isPending}>
            Remove
          </Button>
        )}
      </div>
      {redeploy.isError && <p className="error">{redeploy.error.message}</p>}
      {remove.isError && <p className="error">{remove.error.message}</p>}
      {redeploy.isSuccess && (
        <p className="muted">
          Redeployed
          {redeploy.data.new_digest
            ? `: ${shortDigest(redeploy.data.old_digest)} → ${shortDigest(redeploy.data.new_digest)}`
            : ""}
          {redeploy.data.warnings.map((w) => (
            <span key={w} className="error">
              {" "}
              {w}
            </span>
          ))}
        </p>
      )}

      <h2>Replicas</h2>
      {stats.isError && <p className="error">{stats.error.message}</p>}
      {stats.data?.some((row) => row.partial) && (
        <Banner tone="warning">Some nodes did not report; numbers cover only part of the cluster.</Banner>
      )}
      {stats.data && stats.data.length === 0 && <p className="muted">No running replicas.</p>}
      {stats.data && stats.data.length > 0 && (
        <Table>
          <thead>
            <tr>
              <th>Node</th>
              <th>Replica</th>
              <th>CPU</th>
              <th>Memory</th>
              <th>Network in / out</th>
            </tr>
          </thead>
          <tbody>
            {stats.data.map((r, i) => (
              <tr key={`${r.node}/${r.slot}/${i}`}>
                <td>{r.node}</td>
                {r.error ? (
                  <td colSpan={4} className="error">
                    {r.error}
                  </td>
                ) : (
                  <>
                    <td>{r.slot || ""}</td>
                    <td>{r.cpu.toFixed(1)}%</td>
                    <td>{memoryUse(r.mem, r.mem_limit)}</td>
                    <td>
                      {formatBytes(r.net_rx)} / {formatBytes(r.net_tx)}
                    </td>
                  </>
                )}
              </tr>
            ))}
          </tbody>
        </Table>
      )}
    </>
  );
}
