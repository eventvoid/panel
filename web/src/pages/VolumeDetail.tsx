import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { api, call } from "../api/client";
import type { Service, Volume } from "../api/generated";
import { atLeast, useMe } from "../auth";
import { ActivityTime } from "../components/ActivityTime";
import { Button } from "../components/Button";
import { Chip } from "../components/Chip";
import { useDialogs } from "../components/Dialogs";
import { Select } from "../components/Select";
import { Switch } from "../components/Switch";
import { Table } from "../components/Table";
import { TextField } from "../components/TextField";

export function deleteBlockReason(volume: Pick<Volume, "services">): string | undefined {
  if (volume.services.length === 0) return undefined;
  return `In use by ${volume.services.join(", ")}`;
}

type VolumeDetailViewProps = {
  volume?: Volume;
  nodeHostname: string;
  services: Service[];
  admin: boolean;
  loading: boolean;
  error?: string;
  serviceID: string;
  onServiceID: (v: string) => void;
  target: string;
  onTarget: (v: string) => void;
  readOnly: boolean;
  onReadOnly: (v: boolean) => void;
  attaching: boolean;
  attachError?: string;
  attached?: string;
  onAttach: (e: FormEvent) => void;
  deleting: boolean;
  deleteError?: string;
  onDelete: () => void;
};

export function VolumeDetailView(props: VolumeDetailViewProps) {
  const v = props.volume;
  const serviceIDs = new Map(props.services.map((s) => [s.name, s.id]));
  const attachable = props.services.filter((s) => s.mode !== "global" && s.mode !== "global-job");
  const blocked = v ? deleteBlockReason(v) : undefined;
  const labels = Object.entries(v?.labels ?? {});

  return (
    <>
      <p><Link to="/volumes">Volumes</Link></p>
      {props.loading && <p>Loading…</p>}
      {props.error && <p className="error" role="alert">{props.error}</p>}
      {v && (
        <>
          <h1>{v.name}</h1>
          <dl className="facts">
            <dt>Driver</dt>
            <dd>{v.driver}</dd>
            <dt>Node</dt>
            <dd>{props.nodeHostname}</dd>
            <dt>Created</dt>
            <dd>{v.created_at ? <ActivityTime value={v.created_at} /> : "—"}</dd>
            {labels.length > 0 && (
              <>
                <dt>Labels</dt>
                <dd>{labels.map(([k, val]) => <Chip key={k}>{k}={val}</Chip>)}</dd>
              </>
            )}
          </dl>

          <h2>Consumers</h2>
          {v.services.length > 0 ? (
            <Table scrollLabel="Consumers">
              <thead>
                <tr>
                  <th scope="col">Service</th>
                </tr>
              </thead>
              <tbody>
                {v.services.map((name) => {
                  const id = serviceIDs.get(name);
                  return (
                    <tr key={name}>
                      <th scope="row">{id ? <Link to={`/services/${id}`}>{name}</Link> : name}</th>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          ) : (
            <p className="muted">No service consumers.</p>
          )}

          {props.admin && (
            <>
              <h2>Attach to service</h2>
              <p className="muted">
                Mounts this volume on a standalone service and pins it to {props.nodeHostname}. Swarm may restart tasks when mounts or placement change.
              </p>
              <form className="form" onSubmit={props.onAttach}>
                <Select label="Service" value={props.serviceID} onChange={props.onServiceID} required>
                  <option value="">Choose a service…</option>
                  {attachable.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.name}
                    </option>
                  ))}
                </Select>
                <TextField
                  label="Container path"
                  value={props.target}
                  onChange={props.onTarget}
                  supportingText="Absolute path inside the container (not /)"
                  placeholder="/data"
                  mono
                  required
                />
                <Switch label="Read-only" checked={props.readOnly} onChange={props.onReadOnly} />
                {props.attachError && <p className="error" role="alert">{props.attachError}</p>}
                {props.attached && <p role="status">Attached to {props.attached}.</p>}
                <Button variant="tonal" disabled={props.attaching || !props.serviceID || !props.target.trim()}>
                  {props.attaching ? "Attaching…" : "Attach volume"}
                </Button>
              </form>

              <h2>Delete volume</h2>
              {blocked && <p className="muted">{blocked}. Remove or update those services before deleting.</p>}
              <Button variant="danger" disabled={!!blocked || props.deleting} onClick={props.onDelete}>
                {props.deleting ? "Deleting…" : "Delete volume"}
              </Button>
              {props.deleteError && <p className="error" role="alert">{props.deleteError}</p>}
            </>
          )}
        </>
      )}
    </>
  );
}

export function VolumeDetail() {
  const { node = "", name = "" } = useParams();
  const admin = atLeast(useMe().data?.role, "admin");
  const client = useQueryClient();
  const navigate = useNavigate();
  const { confirm } = useDialogs();
  const [serviceID, setServiceID] = useState("");
  const [target, setTarget] = useState("");
  const [readOnly, setReadOnly] = useState(false);
  const [attached, setAttached] = useState<string>();

  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => call(api.listNodes()) });
  const services = useQuery({ queryKey: ["services"], queryFn: () => call(api.listServices()) });
  const detail = useQuery({
    queryKey: ["volumes", node, name],
    queryFn: () => call(api.getNodeVolume(node, name)),
  });

  const nodeHostname = nodes.data?.find((n) => n.id === node)?.hostname ?? node;

  const attach = useMutation({
    mutationFn: () => call(api.attachServiceVolume(serviceID, { node, name, target: target.trim(), read_only: readOnly || undefined })),
    onSuccess: async () => {
      const svcName = services.data?.find((s) => s.id === serviceID)?.name ?? serviceID;
      setAttached(svcName);
      setTarget("");
      await Promise.all([
        client.invalidateQueries({ queryKey: ["volumes", node] }),
        client.invalidateQueries({ queryKey: ["volumes", node, name] }),
      ]);
    },
  });

  const remove = useMutation({
    mutationFn: () => call(api.removeNodeVolume(node, name)),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["volumes", node] });
      navigate("/volumes", { replace: true });
    },
  });

  return (
    <VolumeDetailView
      volume={detail.data}
      nodeHostname={nodeHostname}
      services={services.data ?? []}
      admin={admin}
      loading={detail.isPending}
      error={detail.isError ? detail.error.message : undefined}
      serviceID={serviceID}
      onServiceID={(v) => {
        setServiceID(v);
        setAttached(undefined);
      }}
      target={target}
      onTarget={setTarget}
      readOnly={readOnly}
      onReadOnly={setReadOnly}
      attaching={attach.isPending}
      attachError={attach.isError ? attach.error.message : undefined}
      attached={attached}
      onAttach={(e) => {
        e.preventDefault();
        setAttached(undefined);
        attach.mutate();
      }}
      deleting={remove.isPending}
      deleteError={remove.isError ? remove.error.message : undefined}
      onDelete={async () => {
        if (await confirm({
          title: `Delete ${name}?`,
          message: `Removes local volume ${name} from ${nodeHostname}. Stored data is deleted.`,
          action: "Delete",
          danger: true,
        })) {
          remove.mutate();
        }
      }}
    />
  );
}
