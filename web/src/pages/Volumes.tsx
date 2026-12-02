import { useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import { Link } from "react-router";
import { api, call } from "../api/client";
import type { Node, Service, Volume } from "../api/generated";
import { atLeast, useMe } from "../auth";
import { Button } from "../components/Button";
import { Dialog } from "../components/Dialog";
import { useDialogs } from "../components/Dialogs";
import { Select } from "../components/Select";
import { Table } from "../components/Table";
import { useTableSort } from "../components/TableSort";
import { TextField } from "../components/TextField";
import { deleteBlockReason } from "./VolumeDetail";

export function volumePath(node: string, name: string) {
  return `/volumes/${encodeURIComponent(node)}/${encodeURIComponent(name)}`;
}

export function filterVolumes(volumes: Volume[], nodeFilter: string, search: string, nodeNames: Map<string, string>): Volume[] {
  const q = search.trim().toLowerCase();
  return volumes.filter((v) => {
    if (nodeFilter && v.node !== nodeFilter) return false;
    if (!q) return true;
    const host = nodeNames.get(v.node) ?? v.node;
    return [v.name, v.driver, host, ...v.services].some((s) => s.toLowerCase().includes(q));
  });
}

function healthyNodes(nodes: Node[]): Node[] {
  return nodes.filter((n) => n.status === "ready" && n.availability === "active");
}

type VolumesViewProps = {
  volumes: Volume[];
  nodes: Node[];
  services: Service[];
  unavailableNodes: string[];
  admin: boolean;
  loading: boolean;
  error?: string;
  search: string;
  onSearch: (v: string) => void;
  nodeFilter: string;
  onNodeFilter: (v: string) => void;
  createOpen: boolean;
  onOpenCreate: () => void;
  onCloseCreate: () => void;
  createNode: string;
  onCreateNode: (v: string) => void;
  createName: string;
  onCreateName: (v: string) => void;
  creating: boolean;
  createError?: string;
  createdName?: string;
  onCreate: (e: FormEvent) => void;
  deletingKey?: string;
  deleteError?: string;
  onDelete: (v: Volume) => void;
};

export function VolumesView(props: VolumesViewProps) {
  const formId = useId();
  const nodeNames = new Map(props.nodes.map((n) => [n.id, n.hostname]));
  const serviceIDs = new Map(props.services.map((s) => [s.name, s.id]));
  const sort = useTableSort<Volume>({
    name: (v) => v.name,
    driver: (v) => v.driver,
    node: (v) => nodeNames.get(v.node) ?? v.node,
    consumers: (v) => v.services.length,
  });
  const rows = sort.rows(filterVolumes(props.volumes, props.nodeFilter, props.search, nodeNames));
  const createChoices = healthyNodes(props.nodes);

  return (
    <>
      <header className="toolbar network-heading">
        <h1>Volumes</h1>
        {props.admin && (
          <Button onClick={props.onOpenCreate} disabled={createChoices.length === 0}>
            Create volume
          </Button>
        )}
      </header>
      <div className="toolbar">
        <TextField label="Search volumes" value={props.search} onChange={props.onSearch} />
        <Select label="Node" value={props.nodeFilter} onChange={props.onNodeFilter}>
          <option value="">All nodes</option>
          {props.nodes.map((n) => (
            <option key={n.id} value={n.id}>
              {n.hostname}
            </option>
          ))}
        </Select>
      </div>
      {props.loading && <p>Loading…</p>}
      {props.error && <p className="error" role="alert">{props.error}</p>}
      {props.unavailableNodes.length > 0 && (
        <p role="status">Local volumes unavailable on {props.unavailableNodes.join(", ")}.</p>
      )}
      {props.createdName && <p role="status">Created volume {props.createdName}.</p>}
      {props.deleteError && <p className="error" role="alert">{props.deleteError}</p>}
      {!props.loading && (rows.length > 0 ? (
        <Table scrollLabel="Volumes">
          <thead>
            <tr>
              {sort.header("name", "Volume")}
              {sort.header("driver", "Driver")}
              {sort.header("node", "Node")}
              {sort.header("consumers", "Consumers")}
              {props.admin && <th scope="col">Actions</th>}
            </tr>
          </thead>
          <tbody>
            {rows.map((v) => {
              const host = nodeNames.get(v.node) ?? v.node;
              const blocked = deleteBlockReason(v);
              const rowKey = `${v.node}/${v.name}`;
              return (
                <tr key={rowKey}>
                  <th scope="row">
                    <Link to={volumePath(v.node, v.name)}>{v.name}</Link>
                  </th>
                  <td>{v.driver}</td>
                  <td>{host}</td>
                  <td>
                    {v.services.length === 0 ? (
                      <span className="muted">None</span>
                    ) : (
                      v.services.map((svcName, i) => {
                        const svcID = serviceIDs.get(svcName);
                        return (
                          <span key={svcName}>
                            {i > 0 && ", "}
                            {svcID ? <Link to={`/services/${svcID}`}>{svcName}</Link> : svcName}
                          </span>
                        );
                      })
                    )}
                  </td>
                  {props.admin && (
                    <td>
                      <div className="table-actions">
                        <Button
                          variant="text"
                          disabled={!!blocked || props.deletingKey === rowKey}
                          onClick={() => props.onDelete(v)}
                        >
                          {props.deletingKey === rowKey ? "Deleting…" : "Delete"}
                        </Button>
                        {blocked && <span className="muted">{blocked}</span>}
                      </div>
                    </td>
                  )}
                </tr>
              );
            })}
          </tbody>
        </Table>
      ) : (
        <p className="muted">{props.volumes.length === 0 ? "No local volumes." : "No volumes match these filters."}</p>
      ))}

      {props.admin && props.createOpen && (
        <Dialog
          headline="Create volume"
          onDismiss={() => {
            if (!props.creating) props.onCloseCreate();
          }}
          actions={
            <>
              <Button type="button" variant="text" disabled={props.creating} onClick={props.onCloseCreate}>
                Cancel
              </Button>
              <Button form={formId} disabled={props.creating || !props.createNode || !props.createName.trim()}>
                {props.creating ? "Creating…" : "Create"}
              </Button>
            </>
          }
        >
          <form id={formId} className="form" onSubmit={props.onCreate}>
            <Select label="Node" value={props.createNode} onChange={props.onCreateNode} disabled={props.creating} required>
              {createChoices.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.hostname}
                </option>
              ))}
            </Select>
            <TextField
              label="Name"
              value={props.createName}
              onChange={props.onCreateName}
              pattern="^[a-zA-Z0-9][a-zA-Z0-9_.-]*$"
              supportingText="Local volume on the selected node"
              placeholder="app-data"
              disabled={props.creating}
              mono
              autoFocus
              required
            />
            {props.createError && <p className="error" role="alert">{props.createError}</p>}
          </form>
        </Dialog>
      )}
    </>
  );
}

export function Volumes() {
  const admin = atLeast(useMe().data?.role, "admin");
  const client = useQueryClient();
  const { confirm } = useDialogs();
  const [search, setSearch] = useState("");
  const [nodeFilter, setNodeFilter] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [createNode, setCreateNode] = useState("");
  const [createName, setCreateName] = useState("");
  const [createdName, setCreatedName] = useState<string>();

  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => call(api.listNodes()) });
  const services = useQuery({ queryKey: ["services"], queryFn: () => call(api.listServices()) });
  const nodeList = nodes.data ?? [];
  const createChoices = healthyNodes(nodeList);

  const volumeQueries = useQueries({
    queries: nodeList.map((n) => ({
      queryKey: ["volumes", n.id],
      queryFn: () => call(api.listNodeVolumes(n.id)),
      enabled: n.status === "ready",
    })),
  });

  const volumes: Volume[] = [];
  const unavailableNodes: string[] = [];
  nodeList.forEach((n, i) => {
    const q = volumeQueries[i];
    if (n.status !== "ready" || q?.isError) {
      unavailableNodes.push(n.hostname);
    } else if (q?.data) {
      volumes.push(...q.data);
    }
  });

  const selectedCreateNode = createChoices.some((n) => n.id === createNode)
    ? createNode
    : createChoices.find((n) => n.id === nodeFilter)?.id ?? createChoices[0]?.id ?? "";

  const create = useMutation({
    mutationFn: () => call(api.createNodeVolume(selectedCreateNode, createName.trim())),
    onSuccess: async (v) => {
      setCreateOpen(false);
      setCreatedName(v.name);
      setCreateName("");
      await client.invalidateQueries({ queryKey: ["volumes", v.node] });
    },
  });

  const remove = useMutation({
    mutationFn: (v: Volume) => call(api.removeNodeVolume(v.node, v.name)),
    onSuccess: async (_data, v) => {
      await client.invalidateQueries({ queryKey: ["volumes", v.node] });
    },
  });

  const nodeNames = new Map(nodeList.map((n) => [n.id, n.hostname]));

  return (
    <VolumesView
      volumes={volumes}
      nodes={nodeList}
      services={services.data ?? []}
      unavailableNodes={unavailableNodes}
      admin={admin}
      loading={nodes.isPending || (nodeList.length > 0 && volumeQueries.some((q, i) => nodeList[i].status === "ready" && q.isPending))}
      error={nodes.isError ? nodes.error.message : undefined}
      search={search}
      onSearch={setSearch}
      nodeFilter={nodeFilter}
      onNodeFilter={setNodeFilter}
      createOpen={createOpen}
      onOpenCreate={() => {
        create.reset();
        setCreatedName(undefined);
        setCreateName("");
        setCreateNode(selectedCreateNode);
        setCreateOpen(true);
      }}
      onCloseCreate={() => {
        setCreateOpen(false);
        create.reset();
      }}
      createNode={selectedCreateNode}
      onCreateNode={setCreateNode}
      createName={createName}
      onCreateName={setCreateName}
      creating={create.isPending}
      createError={create.isError ? create.error.message : undefined}
      createdName={createdName}
      onCreate={(e) => {
        e.preventDefault();
        create.mutate();
      }}
      deletingKey={remove.isPending && remove.variables ? `${remove.variables.node}/${remove.variables.name}` : undefined}
      deleteError={remove.isError ? remove.error.message : undefined}
      onDelete={async (v) => {
        const host = nodeNames.get(v.node) ?? v.node;
        if (await confirm({
          title: `Delete ${v.name}?`,
          message: `Removes local volume ${v.name} from ${host}. Stored data is deleted.`,
          action: "Delete",
          danger: true,
        })) {
          remove.mutate(v);
        }
      }}
    />
  );
}
