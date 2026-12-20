"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type InputHTMLAttributes, type ReactNode } from "react";
import { ApiClient, ApiError, apiBaseFromEnv, errorText } from "@/lib/api";
import { parseRoute, routeHash, type RouteState } from "@/lib/routes";
import * as M from "@/lib/model";
import type {
  APIToken,
  Backup,
  Domain,
  EnvVar,
  Environment,
  MetricPoint,
  Operation,
  OperationEvent,
  Node,
  Project,
  Release,
  Service,
  WebhookInfo,
} from "@/lib/types";
import { Badge, Button, card, control, Empty, Field, FleetArt, Icon, Modal, Tile } from "@/components/ui";

type Action = { kind: string; item?: string };

const serviceTabs = ["Overview", "Releases", "Operations", "Logs", "Metrics", "Env", "Domains", "Attachments", "Backups", "Settings"];
const colors = ["purple", "blue", "green", "pink"];
const titles: Record<string, string> = {
  "new-project": "Create project",
  "new-env": "Create environment",
  "new-service": "Create service",
  deploy: "Deploy service",
  rollback: "Roll back release",
  scale: "Scale replicas",
  destroy: "Destroy service",
  restore: "Restore backup",
  "delete-backup": "Delete backup",
  "env-set": "Set env variable",
  "env-delete": "Delete env variable",
  "env-import": "Import .env",
  "add-domain": "Add custom domain",
  "remove-domain": "Remove custom domain",
  attach: "Attach service",
  detach: "Detach service",
  rotate: "Rotate webhook secret",
  token: "Create API token",
  revoke: "Revoke API token",
  password: "Change password",
  "sign-out": "Sign out",
  "sign-out-all": "Sign out everywhere",
  cancel: "Cancel operation",
};

const confirmation: Record<string, string> = {
  deploy: "Create a release from the configured source. The current active release continues serving until the new release passes its health checks.",
  rollback: "Restore the exact prior runtime snapshot: image or code, command, port, health settings, sealed env state, attachments and replicas. Domains and routing stay unchanged.",
  scale: "Changing replicas creates a new release and operation. A service must have at least one replica.",
  destroy: "This permanently removes the service. Existing backup archives are retained.",
  restore: "Restore temporarily takes the service offline and replaces its persistent data with the backup contents. Data written after this backup is not retained.",
  "delete-backup": "This permanently deletes the selected backup archive.",
  "env-set": "Values are write-only. Add a new key or overwrite an existing one. A live service will restart to apply the new configuration.",
  "env-import": "Paste .env content. Existing keys in the import will be overwritten. Values are never readable after saving.",
  "env-delete": "This key will be removed from the next release. A live service will restart to apply the change.",
  detach: "The connection key will no longer be injected on the next release. A live service will restart.",
  rotate: "The existing signing secret will stop working. Copy the new secret once and update your git provider.",
  revoke: "This token will stop working immediately. Integrations that use it will lose API access.",
  "sign-out": "End this session on this browser.",
  "sign-out-all": "End all existing administrator sessions.",
  cancel: "Cancel before the commit point. The target release will not become active.",
  "remove-domain": "This removes the custom hostname only. The managed hostname stays in place.",
};

function readRoute(): RouteState {
  if (typeof window === "undefined") return { view: "services" };
  return parseRoute(window.location.hash);
}

function isOfflineError(error: unknown): boolean {
  return error instanceof ApiError && (error.status === 0 || error.code === "offline" || error.code === "unreachable");
}

function makeClient(onUnauthorized: () => void): ApiClient {
  return new ApiClient(apiBaseFromEnv(), { onUnauthorized });
}

function emptyDetails(): { releases: Release[]; vars: EnvVar[]; domains: Domain[]; attachments: { id: string; provider_id: string; env_key: string }[]; backups: Backup[]; webhook: WebhookInfo | null } {
  return { releases: [], vars: [], domains: [], attachments: [], backups: [], webhook: null };
}

function mapServiceLite(service: Service): M.ServiceView {
  return M.mapService(service, emptyDetails(), "");
}

export function OperationList({ operations, open, all }: { operations: M.OperationView[]; open: (o: M.OperationView) => void; all?: () => void }) {
  return <section className={card}>
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-5 py-2"><div className="flex items-center gap-2.5"><Icon name="activity" className="text-accent"/><h2 className="text-base font-bold">{all ? "Recent operations" : "Operation history"}</h2></div>{all && <Button variant="quiet" onClick={all}>View all <Icon name="arrow" size={15}/></Button>}</div>
    {operations.length ? <ul className="divide-y divide-line">{operations.map(o => <li key={o.id}><button onClick={() => open(o)} className="grid min-h-14 w-full grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 px-5 py-2.5 text-left hover:bg-[#faf9ff] sm:grid-cols-[minmax(0,1.1fr)_minmax(0,.8fr)_120px_116px_16px]">
      <span className="flex items-center gap-2.5 text-sm font-bold"><span className="grid size-7 shrink-0 place-items-center rounded-md bg-[#f2effb] text-accent"><Icon name={o.kind === "Rollback" ? "refresh" : "activity"} size={15}/></span>{o.kind}</span>
      <span className="text-sm text-muted max-sm:order-3">{o.name} {o.error && <span className="sr-only">{o.error}</span>}</span>
      <span className="justify-self-start"><Badge>{o.status}</Badge></span><time className="text-right text-sm text-muted max-sm:order-4" title={M.utc(o.time)}>{M.relative(o.time)}</time><Icon name="chevron" size={15} className="justify-self-end text-muted max-sm:hidden"/>
    </button></li>)}</ul> : <Empty title="No operations yet" text="Deploy or change a service to see its progress here."/>}
  </section>;
}

function OperationFilters({ filter, setFilter, scope, setScope }: { filter: string; setFilter: (v: string) => void; scope?: string; setScope?: (v: string) => void }) {
  return <div className="mb-4 flex flex-wrap gap-3">{setScope && <label className="flex items-center gap-2 text-sm font-semibold">Scope<select className={control} value={scope} onChange={e => setScope(e.target.value)}><option>Environment</option><option>Project</option></select></label>}<label className="flex items-center gap-2 text-sm font-semibold">Status<select className={control} value={filter} onChange={e => setFilter(e.target.value)}>{["All statuses", "Pending", "Running", "Succeeded", "Failed", "Cancelled"].map(x => <option key={x}>{x}</option>)}</select></label></div>;
}

function Panel({ title, text, action, children }: { title: string; text?: string; action?: ReactNode; children: ReactNode }) {
  return <section className={card}><div className="flex flex-wrap items-center justify-between gap-3 border-b border-line px-5 py-3.5"><div><h2 className="text-lg font-bold tracking-tight">{title}</h2>{text && <p className="mt-0.5 text-sm text-muted">{text}</p>}</div>{action}</div>{children}</section>;
}

export function NodesView({ client, nodes, refresh, notice }: { client: ApiClient; nodes: M.NodeView[]; refresh: () => void; notice: (value: string) => void }) {
  const [command, setCommand] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const createKey = async () => {
    setBusy("key");
    setError("");
    try {
      const result = await client.post<{ command: string }>("/nodes/enroll-keys", {});
      setCommand(result.command);
      refresh();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy("");
    }
  };
  const toggleDrain = async (node: M.NodeView) => {
    setBusy(node.id);
    setError("");
    try {
      await client.patch(`/nodes/${encodeURIComponent(node.id)}`, { draining: !node.draining });
      refresh();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy("");
    }
  };
  const removeNode = async (node: M.NodeView) => {
    setBusy(node.id);
    setError("");
    try {
      await client.delete(`/nodes/${encodeURIComponent(node.id)}`);
      refresh();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy("");
    }
  };
  return <div className="grid gap-5">
    <div><div className="mb-1.5 flex items-center gap-2 text-xs font-bold tracking-[.14em] text-muted uppercase"><Icon name="layers" size={15}/> Advanced</div><h1 className="text-[34px] leading-tight font-bold tracking-[-.05em]">Nodes</h1><p className="mt-1.5 text-sm text-muted">Control plane and worker machines available for automatic or explicit placement.</p></div>
    <Panel title="Cluster nodes" text="Workers connect outbound with mTLS; public ingress stays on the control plane." action={<Button variant="primary" icon="plus" disabled={busy === "key"} onClick={() => void createKey()}>{busy === "key" ? "Creating…" : "Create enrollment key"}</Button>}>
      {error && <div role="alert" className="border-b border-line bg-[#fff1f4] px-5 py-3 text-sm text-[#892d45]">{error}</div>}
      {command && <div className="grid gap-2 border-b border-line bg-[#faf9fd] px-5 py-4"><p className="text-sm font-semibold">Install the agent on the worker, then run:</p><code className="block overflow-x-auto rounded-lg bg-white p-3 text-xs break-all">{command}</code><p className="text-sm text-muted">The key is single-use and expires automatically. Put the worker on a network reachable from this control plane.</p></div>}
      {nodes.length ? <div role="table" aria-label="Nodes" className="divide-y divide-line">
        {nodes.map(node => <div role="row" key={node.id} className="grid gap-3 px-5 py-3.5 sm:grid-cols-[minmax(0,1.1fr)_minmax(0,.8fr)_minmax(0,.9fr)_auto] sm:items-center">
          <div className="min-w-0"><p className="truncate font-mono text-sm font-semibold">{node.name}</p><p className="mt-0.5 truncate text-xs text-muted">{node.id}{node.local ? " · control plane" : node.os ? ` · ${node.os}/${node.arch}` : ""}</p></div>
          <div><Badge>{node.local ? "Live" : node.status === "online" ? "Live" : node.status === "offline" ? "Inactive" : "Pending"}</Badge>{node.draining && <span className="ml-2 text-xs font-semibold text-[#815111]">Draining</span>}</div>
          <div className="min-w-0 text-sm text-muted">{node.local ? "Local Docker" : node.address ? `${node.address}:${node.port}` : "—"}{node.agent && <span className="block text-xs">{node.agent}</span>}</div>
          {!node.local && <div className="flex flex-wrap justify-end gap-2"><Button disabled={busy === node.id} onClick={() => void toggleDrain(node)}>{node.draining ? "Undrain" : "Drain"}</Button><Button variant="danger" disabled={busy === node.id} onClick={() => void removeNode(node)}>Remove</Button></div>}
        </div>)}
      </div> : <Empty title="No nodes yet" text="Create an enrollment key and run flotilla-agent enroll on a worker."/>}
    </Panel>
  </div>;
}

function Details({ rows }: { rows: [string, ReactNode][] }) {
  return <dl className="grid gap-4 p-5 sm:grid-cols-2 xl:grid-cols-3">{rows.map(([label, value]) => <div key={label} className="min-w-0"><dt className="mb-1 text-sm font-medium text-muted">{label}</dt><dd className="break-words text-sm font-semibold">{value || "—"}</dd></div>)}</dl>;
}

export function OperationDetail({ operation: o, service, back, retry, cancel, openRelease, environment }: { operation: M.OperationView; service?: M.ServiceView; back: () => void; retry: () => void; cancel: () => void; openRelease: () => void; environment: () => void }) {
  const flow = M.stages(o), position = flow.indexOf(o.stage);
  return <div className="grid gap-5">
    <div><Button variant="quiet" onClick={back}>‹ Back to operations</Button><div className="mt-2 flex flex-wrap items-center gap-3"><h1 className="text-3xl font-bold tracking-tight">{o.kind}</h1><Badge>{o.status}</Badge></div><p className="mt-2 break-all text-sm text-muted">{o.name} · {o.id}</p></div>
    {o.error && <div role="alert" className="rounded-xl border border-[#efcbd3] bg-[#fff1f4] p-4 text-sm text-[#892d45]">{o.error} {service?.active && "The previous active release remains available."}</div>}
    {o.kind === "Destroy" && o.status === "Succeeded" && <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-line bg-white p-4 text-sm">Service destroyed. Existing backup archives were retained.<Button onClick={environment}>Return to environment</Button></div>}
    <Panel title="Progress" text={M.busy(o) ? M.canCancel(o) ? "Cancellation is available until the commit point." : "The commit point has passed. This operation can no longer be cancelled." : "Final operation status."} action={M.canCancel(o) ? <Button onClick={cancel}>Cancel operation</Button> : o.status === "Failed" && service ? <Button variant="primary" icon="refresh" onClick={retry}>Retry operation</Button> : undefined}>
      <div className="p-5"><progress aria-label="Operation progress" value={o.status === "Succeeded" ? flow.length : Math.max(0, position)} max={flow.length} className="h-2 w-full accent-accent"/><ol className="mt-3 flex flex-wrap gap-2">{flow.map((stage, i) => <li key={stage} className={`rounded-md px-2 py-1 text-sm ${i === position ? "bg-[#eee8ff] font-bold text-[#4933a8]" : "bg-canvas text-muted"}`}>{i < position ? "✓ " : ""}{stage}</li>)}</ol></div>
      <Details rows={[["Stage", o.stage], ["Target release", o.target && service ? <Button variant="quiet" onClick={openRelease}>{o.target}</Button> : o.target], ["Created · UTC", M.utc(o.time)], ["Started · UTC", o.events.length > 1 ? M.utc(o.events[1].time) : undefined], ["Last event · UTC", M.utc(o.events.at(-1)?.time || o.time)], ["Finished · UTC", !M.busy(o) ? M.utc(o.events.at(-1)?.time || o.time) : undefined]]}/>
    </Panel>
    <Panel title="Operation events" text="Events are shown in the order they occurred."><ol aria-live="polite" className="divide-y divide-line">{o.events.length ? o.events.map((e, i) => <li className="grid gap-1 px-5 py-3 text-sm sm:grid-cols-[165px_110px_1fr]" key={`${e.id}-${i}`}><time className="text-muted">{M.utc(e.time)}</time><strong>{e.stage}</strong><span className="text-muted">{e.message}</span></li>) : <li className="px-5 py-3 text-sm text-muted">Loading operation events…</li>}</ol></Panel>
  </div>;
}

function OperationDetailRoute({
  client,
  operationId,
  initial,
  serviceById,
  back,
  retry,
  cancel,
  openRelease,
  environment,
  onTerminal,
}: {
  client: ApiClient;
  operationId: string;
  initial?: M.OperationView;
  serviceById: Map<string, M.ServiceView>;
  back: () => void;
  retry: (o: M.OperationView) => void;
  cancel: () => void;
  openRelease: (o: M.OperationView) => void;
  environment: () => void;
  onTerminal: () => void;
}) {
  const [operation, setOperation] = useState<M.OperationView | null>(initial ?? null);
  const [error, setError] = useState("");
  const eventsRef = useRef<M.OperationEventView[]>(initial?.events ?? []);
  const serviceMapRef = useRef(serviceById);
  const terminalRef = useRef(false);
  const onTerminalRef = useRef(onTerminal);
  const operationRef = useRef<M.OperationView | null>(initial ?? null);

  useEffect(() => {
    serviceMapRef.current = serviceById;
  }, [serviceById]);

  useEffect(() => {
    onTerminalRef.current = onTerminal;
  }, [onTerminal]);

  useEffect(() => {
    let cancelled = false;
    let lastEventId = 0;
    let pollTimer: ReturnType<typeof setTimeout> | undefined;
    const controller = new AbortController();

    const applyOperation = (raw: Operation) => {
      if (cancelled) return;
      const mapped = M.mapOperation(raw, serviceMapRef.current, eventsRef.current);
      setOperation((previous) => ({ ...mapped, events: eventsRef.current.length ? eventsRef.current : previous?.events ?? [] }));
      operationRef.current = mapped;
      setError("");
      if (!M.busy(mapped)) {
        if (!terminalRef.current) {
          terminalRef.current = true;
          onTerminalRef.current();
        }
      }
    };

    const poll = async () => {
      if (cancelled) return;
      try {
        const raw = await client.get<Operation>(`/operations/${encodeURIComponent(operationId)}`);
        applyOperation(raw);
        if (!cancelled && (raw.status === "pending" || raw.status === "running")) {
          pollTimer = setTimeout(poll, 1000);
        }
      } catch (err) {
        if (!cancelled) {
          setError(errorText(err));
          pollTimer = setTimeout(poll, 2000);
        }
      }
    };

    const connectEvents = async () => {
      while (!cancelled) {
        try {
          await client.streamOperationEvents(
            operationId,
            lastEventId,
            (event, data, id) => {
              if (cancelled) return;
              if (id > lastEventId) lastEventId = id;
              if (event === "error") return;
              try {
                const parsed = JSON.parse(data) as OperationEvent;
                const mapped = M.mapOperationEvent(parsed);
                if (eventsRef.current.some((existing) => existing.id === mapped.id)) return;
                eventsRef.current = [...eventsRef.current, mapped].sort((a, b) => a.id - b.id);
                setOperation((previous) => previous ? { ...previous, events: eventsRef.current } : previous);
              } catch {
                return;
              }
            },
            controller.signal,
          );
        } catch (err) {
          if (cancelled) return;
          if (err instanceof ApiError && err.status === 401) return;
        }
        if (cancelled) return;
        const current = operationRef.current;
        if (current && !M.busy(current)) return;
        await new Promise((resolve) => setTimeout(resolve, 1000));
      }
    };

    void poll();
    void connectEvents();
    return () => {
      cancelled = true;
      if (pollTimer) clearTimeout(pollTimer);
      controller.abort();
    };
  }, [client, operationId]);

  if (!operation) {
    return <div className="grid gap-5"><div><Button variant="quiet" onClick={back}>‹ Back to operations</Button></div>{error ? <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#efcbd3] bg-[#fff1f4] p-4 text-sm text-[#892d45]"><span>{error}</span><Button onClick={() => window.location.reload()}>Retry</Button></div> : <section className={card}><Empty title="Loading operation" text="Fetching the latest operation status and events."/></section>}</div>;
  }
  const service = serviceById.get(operation.service);
  return <div className="grid gap-5">
    {error && <div role="alert" className="rounded-xl border border-[#efcbd3] bg-[#fff1f4] p-4 text-sm text-[#892d45]">{error}</div>}
    <OperationDetail operation={operation} service={service} back={back} retry={() => retry(operation)} cancel={cancel} openRelease={() => openRelease(operation)} environment={environment}/>
  </div>;
}

function ReleaseDetail({
  client,
  service,
  release: r,
  back,
  rollback,
  operation,
  track,
}: {
  client: ApiClient;
  service: M.ServiceView;
  release: M.ReleaseView;
  back: () => void;
  rollback: () => void;
  operation?: M.OperationView;
  track: (o: M.OperationView) => void;
}) {
  const [build, setBuild] = useState(false);
  const [buildLog, setBuildLog] = useState("");
  const [buildError, setBuildError] = useState("");
  const [buildDone, setBuildDone] = useState(false);

  useEffect(() => {
    if (!build) return;
    const controller = new AbortController();
    let cancelled = false;
    setBuildLog("");
    setBuildError("");
    setBuildDone(false);
    void client.streamBuildLog(
      r.id,
      (event, data) => {
        if (cancelled) return;
        if (event === "log") setBuildLog((previous) => previous + data);
        if (event === "done") setBuildDone(true);
      },
      controller.signal,
    ).then(() => {
      if (!cancelled) setBuildDone(true);
    }).catch((err) => {
      if (cancelled || controller.signal.aborted) return;
      setBuildError(errorText(err));
      setBuildDone(true);
    });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [build, client, r.id]);

  return <div className="grid gap-5"><div><Button variant="quiet" onClick={back}>‹ Back to releases</Button><div className="mt-2 flex flex-wrap items-center gap-3"><h1 className="break-all text-3xl font-bold tracking-tight">{r.id}</h1><Badge>{r.status}</Badge></div><p className="mt-2 text-sm text-muted">{service.name} · {M.utc(r.time)}</p></div>
    <Panel title="Runtime snapshot" text="Immutable release. Secret values and domain settings are not included." action={["Active", "Inactive", "Built"].includes(r.status) && !r.message && service.active !== r.id ? <Button onClick={rollback} icon="refresh">Roll back to this release</Button> : undefined}><Details rows={[["Source", r.runtime.source], ["Image or repository", r.runtime.image || r.runtime.repo], ["Git ref", r.runtime.ref], ["Build path", r.runtime.path], ["Port", r.runtime.port], ["Health path", r.runtime.health], ["Replicas", r.runtime.replicas], ["Start command", r.runtime.command], ["Engine", r.runtime.engine], ["Data path", r.runtime.dataPath], ["Env snapshot", r.keys.length ? r.keys.join(", ") : "Sealed in release"], ["Attachment keys", r.attachments.join(", ")], ["Rollback of", r.from]]}/></Panel>
    {r.message && <div role="alert" className="rounded-xl bg-[#fff1f4] p-4 text-sm text-[#892d45]">{r.message}</div>}
    {r.runtime.source === "git" && <Panel title="Build log" text="Build output for this git release." action={<><Button onClick={() => setBuild(!build)} aria-expanded={build}>{build ? "Hide log" : "Show build log"}</Button>{operation && <Button onClick={() => track(operation)}>Track operation</Button>}</>}>{build && <>{buildError && <div role="alert" className="border-b border-[#efcbd3] bg-[#fff1f4] px-5 py-3 text-sm text-[#892d45]">{buildError}</div>}<pre className="overflow-auto bg-[#211b36] p-5 font-mono text-sm text-[#ede6ff]">{buildLog || (buildDone ? "No build output recorded." : "Loading build log…")}</pre></>}</Panel>}
  </div>;
}

export function ServiceView({
  client,
  s,
  view,
  model,
  status,
  operation,
  modal,
  openOp,
  retry,
  openRelease,
  openTab,
  verifyDomain,
  createBackup,
  downloadBackup,
  notice,
  offline,
}: {
  client: ApiClient;
  s: M.ServiceView;
  view: string;
  model: M.Model;
  status: string;
  operation?: M.OperationView;
  modal: (kind: string, item?: string) => void;
  openOp: (o: M.OperationView) => void;
  retry: (o: M.OperationView) => void;
  openRelease: (r: M.ReleaseView) => void;
  openTab: (v: string) => void;
  verifyDomain: (d: M.DomainView) => void;
  createBackup: () => void;
  downloadBackup: (b: M.BackupView) => void;
  notice: (message: string) => void;
  offline: boolean;
}) {
  const [domainInfo, setDomainInfo] = useState("");
  const [domainCheck, setDomainCheck] = useState("");
  const latest = model.operations.filter(o => o.service === s.id);
  const failedConfig = latest.find(o => (o.rawKind === "restart" || o.rawKind === "config_change") && o.status === "Failed");
  const a = M.active(s), domain = s.domains.find(d => d.managed) ?? s.domains[0];
  const restartPending = failedConfig?.status === "Failed" && s.desired === failedConfig.target;
  if (view === "logs") return <Logs client={client} service={s} offline={offline}/>;
  if (view === "metrics") return <Metrics client={client} service={s}/>;
  if (view === "releases") return <Panel title="Release history" text="Runtime snapshots are appended, never overwritten.">{s.releases.length ? <ul className="divide-y divide-line">{s.releases.map(r => <li key={r.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3"><div className="min-w-0"><button onClick={() => openRelease(r)} className="min-h-11 max-w-full break-all text-left font-mono text-sm font-semibold text-accent hover:underline">{r.id}</button><p className="break-words text-sm text-muted">{r.runtime.source === "git" ? `Git · ${r.runtime.ref}` : r.runtime.image} · {M.utc(r.time)}{r.from && ` · Rollback of ${r.from}`}</p></div><div className="flex flex-wrap items-center gap-2"><Badge>{r.status}</Badge>{s.desired === r.id && <span className="rounded bg-[#f1ebff] px-2 py-1 text-xs font-bold text-accent">Desired</span>}{r.id !== s.active && ["Active", "Inactive", "Built"].includes(r.status) && !r.message && <Button onClick={() => modal("rollback", r.id)}>Roll back</Button>}</div></li>)}</ul> : <Empty title="No releases yet" text="Deploy this service to create its first runtime snapshot." action={<Button onClick={() => modal("deploy")}>Deploy service</Button>}/>}</Panel>;
  if (view === "env") return <div className="grid gap-4">
    {restartPending && failedConfig && <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[#edcfaa] bg-[#fff6e7] p-4 text-sm text-[#794819]">Pending restart · The previous release is still serving.<Button onClick={() => retry(failedConfig)}>Retry restart</Button></div>}
    {operation && (operation.rawKind === "restart" || operation.rawKind === "config_change") && <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[#f1ebff] p-4 text-sm">Config restart in progress.<Button onClick={() => openOp(operation)}>Track restart</Button></div>}
    <Panel title="Env variables" text="Saved values are write-only and cannot be read again. Changes apply to the next release." action={<div className="flex flex-wrap gap-2"><Button onClick={() => modal("env-import")}>Import .env</Button><Button variant="primary" icon="plus" onClick={() => modal("env-set")}>Set variable</Button></div>}>{s.vars.length ? <ul className="divide-y divide-line">{s.vars.map(v => <li key={v.key} className="flex flex-wrap items-center justify-between gap-2 px-5 py-3"><div><strong className="break-all font-mono text-sm">{v.key}</strong><p className="mt-1 text-sm text-muted">Updated {M.utc(v.time)}</p></div><div className="flex flex-wrap items-center gap-2"><Badge>{v.secret ? "Secret" : "Plain"}</Badge><Button onClick={() => modal("env-set", v.key)}>Overwrite</Button><Button variant="quiet" onClick={() => modal("env-delete", v.key)}>Delete</Button></div></li>)}</ul> : <Empty title="No env variables" text="Add a key or import a .env file to configure this service."/>}</Panel>
  </div>;
  if (view === "domains") return <Panel title="Domains" text="Managed hostnames stay in place. HTTP redirects to HTTPS." action={<Button variant="primary" icon="plus" onClick={() => modal("add-domain")}>Add custom domain</Button>}><ul className="divide-y divide-line">{s.domains.map(d => <li key={d.id} className="px-5 py-4">
    <div className="flex flex-wrap items-start justify-between gap-3"><div className="min-w-0"><p className="break-all text-sm font-bold">{d.host}</p><p className="mt-1 text-sm text-muted">{d.managed ? "Managed hostname" : "Custom hostname"}{d.expires && ` · Certificate expires ${M.utc(d.expires)}`}</p></div><div className="flex flex-wrap items-center gap-2"><span className="text-sm text-muted">DNS</span><Badge>{d.dns}</Badge><span className="text-sm text-muted">TLS</span><Badge>{d.cert}</Badge></div></div>
    {d.certError && <p role="alert" className="mt-2 text-sm text-[#9a2440]">{d.certError}</p>}
    {!d.managed && <><div className="mt-2 flex flex-wrap gap-2"><Button aria-expanded={domainInfo === d.host} onClick={() => setDomainInfo(domainInfo === d.host ? "" : d.host)}>DNS instructions</Button><Button onClick={() => { if (offline) { notice("Network offline. Retry DNS verification when connected."); return } setDomainCheck(d.host); verifyDomain(d); }}>Verify DNS</Button><Button variant="quiet" onClick={() => modal("remove-domain", d.id)}>Remove</Button></div>{domainInfo === d.host && <p className="mt-3 break-words rounded-lg bg-canvas p-3 text-sm text-muted">{d.dnsInstructions || <>Point a CNAME record for <strong>{d.host}</strong> to <strong>{d.dnsTarget || domain?.host || "the managed hostname"}</strong>. For an apex hostname, use your DNS provider’s equivalent alias record. Verify when the record has propagated.</>}</p>}{domainCheck === d.host && <p role="status" className="mt-2 text-sm text-muted">DNS verification requested. Status refreshes from the API.</p>}</>}
  </li>)}</ul></Panel>;
  if (view === "attachments") return <Panel title="Attachments" text="A provider must be in this environment. Connection values are injected at runtime and never shown." action={<Button variant="primary" icon="plus" onClick={() => modal("attach")}>Attach service</Button>}>{s.attachments.length ? <ul className="divide-y divide-line">{s.attachments.map(a => <li key={a.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3"><div><p className="break-all font-mono text-sm font-semibold">{a.key}</p><p className="mt-1 text-sm text-muted">Provider: {model.services.find(x => x.id === a.provider)?.name || "Unavailable"}</p></div><Button onClick={() => modal("detach", a.key)}>Detach</Button></li>)}</ul> : <Empty title="No attachments" text="Attach a provider service to inject a connection value into the next release."/>}</Panel>;
  if (view === "backups") return <Panel title="Volume backups" text="Manual archives of persistent data. Restore temporarily takes the service offline." action={<Button variant="primary" icon="plus" onClick={() => offline ? notice("Offline. Reconnect to create a backup.") : createBackup()}>Create backup</Button>}>{s.backups.length ? <ul className="divide-y divide-line">{s.backups.map(b => <li key={b.id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3"><div><p className="break-all text-sm font-semibold">{b.name}</p><p className="mt-1 text-sm text-muted">{b.size} · {M.utc(b.time)}</p></div><div className="flex flex-wrap gap-2"><Button onClick={() => downloadBackup(b)}>Download</Button><Button onClick={() => modal("restore", b.id)}>Restore</Button><Button variant="quiet" onClick={() => modal("delete-backup", b.id)}>Delete</Button></div></li>)}</ul> : <Empty title="No backups yet" text="Create a volume backup before changes that could affect persistent data."/>}</Panel>;
  if (view === "settings") return <div className="grid gap-5">
    {s.runtime.source === "git" && <Panel title="Git webhook" text="Only signed pushes matching the configured ref trigger a deploy. Duplicate deliveries are ignored." action={<Button onClick={() => modal("rotate")}>Rotate secret</Button>}><Details rows={[["Endpoint", s.webhook?.endpoint || `—`], ["Configured ref", s.webhook?.ref || s.runtime.ref], ["Secret", s.webhook?.rotatedAt ? "Rotated · value cannot be read" : s.webhook?.configured ? "Write-only" : "Not configured"]]}/></Panel>}
    <Panel title="Destroy service" text="Destroy permanently removes this service. Backup archives are retained." action={<Button variant="danger" onClick={() => modal("destroy")}>Destroy service</Button>}><p className="p-5 text-sm text-muted">{s.type === "database" ? "Destroy requires deleting persistent data. Create and download a backup first if you need to keep it." : "The managed hostname will no longer serve traffic for this service."}</p></Panel>
  </div>;
  return <div className="grid gap-5">
    {operation && <Panel title={`${operation.kind} in progress`} text={`${operation.stage} · ${operation.id}`} action={<Button onClick={() => openOp(operation)}>Track operation</Button>}><p className="p-5 text-sm text-muted">{a ? "The active release continues serving until the new release passes its health checks and commits." : "The first release is not serving traffic yet."}</p></Panel>}
    {restartPending && failedConfig && <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[#edcfaa] bg-[#fff6e7] p-4 text-sm text-[#794819]">Config restart failed. A restart is pending; the previous release is still serving.<Button onClick={() => retry(failedConfig)}>Retry restart</Button></div>}
    {!a && !operation && <div className={card}><Empty title="Ready for your first deploy" text="This service has been created but is not serving traffic." action={<Button variant="primary" onClick={() => modal("deploy")}>Deploy service</Button>}/></div>}
    <Panel title="Service health" action={<Badge>{status}</Badge>}><Details rows={[["Public hostname", domain?.host || "—"], ["Managed certificate", <Badge key="cert">{domain?.cert || "None"}</Badge>], ["Healthy / desired replicas", `${a?.runtime.replicas || 0} / ${M.desired(s)?.runtime.replicas || s.runtime.replicas}`], ["Active release", a && <Button variant="quiet" onClick={() => openRelease(a)}>{a.id}</Button>], ["Desired release", s.desired && <Button variant="quiet" onClick={() => { const r = s.releases.find(x => x.id === s.desired); if (r) openRelease(r) }}>{s.desired}</Button>], ["Configuration", restartPending ? "Restart pending" : operation && (operation.rawKind === "restart" || operation.rawKind === "config_change") ? "Restarting" : a ? "Applied" : "Applies on deploy"]]}/></Panel>
    <OperationList operations={latest.slice(0, 4)} open={openOp} all={() => openTab("operations")}/>
  </div>;
}

export function Logs({ client, service, offline }: { client: ApiClient; service: M.ServiceView; offline: boolean }) {
  const [tail, setTail] = useState("100");
  const [since, setSince] = useState("1h");
  const [query, setQuery] = useState("");
  const [follow, setFollow] = useState(false);
  const [lines, setLines] = useState<{ time: number; text: string }[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [streamState, setStreamState] = useState<"idle" | "live" | "reconnecting">("idle");
  const historyAbort = useRef<AbortController | null>(null);

  const loadHistory = useCallback(async () => {
    historyAbort.current?.abort();
    const controller = new AbortController();
    historyAbort.current = controller;
    const collected: { time: number; text: string }[] = [];
    setLoading(true);
    setError("");
    try {
      await client.streamLogs(
        service.id,
        { tail: Math.min(1000, Math.max(1, Number(tail) || 100)), since, filter: query, follow: false },
        (event, data) => {
          if (event === "log") collected.push({ time: Date.now(), text: data });
          else if (event === "error") setError(data || "Log stream unavailable");
        },
        controller.signal,
      );
      if (!controller.signal.aborted) {
        setLines(collected.slice(-Math.min(1000, Math.max(1, Number(tail) || 100))));
        setLoading(false);
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setError(errorText(err));
        setLoading(false);
      }
    }
  }, [client, query, service.id, since, tail]);

  useEffect(() => {
    if (follow) return;
    void loadHistory();
    return () => historyAbort.current?.abort();
    // reload on service/range/tail changes; refresh handles the current filter
  }, [follow, service.id, since, tail]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!follow || offline) return;
    let cancelled = false;
    let controller: AbortController | null = null;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    const run = async () => {
      while (!cancelled) {
        controller = new AbortController();
        try {
          setStreamState("live");
          await client.streamLogs(
            service.id,
            { tail: Math.min(1000, Math.max(1, Number(tail) || 100)), since, filter: query, follow: true },
            (event, data) => {
              if (cancelled) return;
              if (event === "log") {
                setLines((previous) => {
                  const next = [...previous, { time: Date.now(), text: data }];
                  return next.length > 1000 ? next.slice(-1000) : next;
                });
              } else if (event === "error") {
                setError(data || "Log stream unavailable");
              }
            },
            controller.signal,
          );
        } catch (err) {
          if (!cancelled) setError(errorText(err));
        }
        if (cancelled) return;
        setStreamState("reconnecting");
        await new Promise<void>((resolve) => { retryTimer = setTimeout(resolve, 1200); });
      }
    };
    void run();
    return () => {
      cancelled = true;
      if (retryTimer) clearTimeout(retryTimer);
      controller?.abort();
      setStreamState("idle");
    };
  }, [client, follow, offline, query, service.id, since, tail]);

  const filtered = lines.filter((line) => line.text.toLowerCase().includes(query.toLowerCase()));
  const visible = filtered.slice(-Math.min(1000, Math.max(1, Number(tail) || 100)));
  const status = offline ? "Disconnected · will reconnect when online" : follow ? (streamState === "reconnecting" ? "Reconnecting · following new lines" : "Live · following new lines") : loading ? "Loading logs…" : "Historical logs";
  return <Panel title="Runtime logs" text="Aggregated across replicas. Secrets are redacted before delivery." action={<Button icon="play" aria-pressed={follow} onClick={() => { setError(""); if (!follow) setLines([]); setFollow(!follow); }} disabled={offline && !follow}>{follow ? "Pause follow" : "Follow live"}</Button>}>
    <div className="flex flex-wrap items-end gap-3 px-5 py-4"><Field label="Tail lines"><input className={`${control} w-24`} type="number" min="1" max="1000" value={tail} onChange={e => setTail(e.target.value)}/></Field><Field label="Since"><select className={control} value={since} onChange={e => setSince(e.target.value)}>{["5m", "1h", "24h"].map(x => <option key={x}>{x}</option>)}</select></Field><Field label="Filter text"><input className={control} value={query} onChange={e => setQuery(e.target.value)} placeholder="e.g. health"/></Field><Button icon="refresh" onClick={() => void loadHistory()} disabled={offline || loading}>Refresh</Button></div>
    <div role="status" className="border-t border-line px-5 py-2 text-sm text-muted">{status} · {visible.length} shown · Latest 1,000 lines maximum{lines.length >= 1000 ? " · Older lines truncated" : ""}</div>
    {error && <div role="alert" className="mx-5 my-3 rounded-lg border border-[#efcbd3] bg-[#fff1f4] p-3 text-sm text-[#892d45]">{error}</div>}
    {!visible.length ? <Empty title={loading ? "Loading logs" : "No matching log lines"} text="Deploy a release or adjust the time range and filter."/> : <div tabIndex={0} aria-label="Log output" className="max-h-[460px] overflow-auto rounded-b-xl bg-[#211b36] px-5 py-4">{visible.map((l, i) => <div key={`${l.time}-${i}`} className="break-words py-1 font-mono text-sm text-[#eee7ff]"><time className="mr-3 text-[#c9bbee]">{new Date(l.time).toISOString()}</time>{l.text}</div>)}</div>}
  </Panel>;
}

export function Metrics({ client, service }: { client: ApiClient; service: M.ServiceView }) {
  const [range, setRange] = useState("1h");
  const [samples, setSamples] = useState<MetricPoint[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let cancelled = false;
    if (!service.active) {
      setSamples([]);
      return;
    }
    setLoading(true);
    setError("");
    client.get<{ samples?: MetricPoint[] } | MetricPoint[]>(`/services/${encodeURIComponent(service.id)}/metrics`, new URLSearchParams({ range }))
      .then((data) => {
        if (cancelled) return;
        setSamples(Array.isArray(data) ? data : data.samples ?? []);
        setLoading(false);
      })
      .catch((err) => {
        if (cancelled) return;
        setError(errorText(err));
        setLoading(false);
      });
    return () => { cancelled = true; };
  }, [client, reloadKey, range, service.active, service.id]);

  const points = (values: number[]) => {
    if (!values.length) return "";
    const max = Math.max(...values, 1);
    const min = Math.min(...values, 0);
    const span = max - min || 1;
    const denominator = Math.max(1, values.length - 1);
    return values.map((value, index) => `${((index * 320) / denominator).toFixed(1)},${(64 - ((value - min) / span) * 44).toFixed(1)}`).join(" ");
  };

  const list = samples ?? [];
  const latest = list.at(-1);
  const cards: { label: string; value: string; color: string; series: number[]; second?: number[] }[] = [
    { label: "CPU usage", value: latest ? `${latest.cpu_percent.toFixed(1)}%` : "—", color: "#6449d8", series: list.map((s) => s.cpu_percent) },
    { label: "Memory used / limit", value: latest ? `${M.formatBytes(latest.mem_used_bytes)} / ${M.formatBytes(latest.mem_limit_bytes)}` : "—", color: "#346ab5", series: list.map((s) => s.mem_used_bytes) },
    { label: "Network RX / TX", value: latest ? `${M.formatBytes(latest.network_rx_bytes)} / ${M.formatBytes(latest.network_tx_bytes)}` : "—", color: "#147b65", series: list.map((s) => s.network_rx_bytes), second: list.map((s) => s.network_tx_bytes) },
    { label: "Restarts", value: latest ? `${latest.restart_count}` : "—", color: "#8e4990", series: list.map((s) => s.restart_count) },
  ];

  return <div className="grid gap-4"><Panel title="Metrics" text="Sampled every 15 seconds · retained 24 hours · longer ranges are downsampled." action={<div className="flex gap-1" aria-label="Metrics time range">{["5m", "1h", "24h"].map(t => <Button variant={range === t ? "primary" : "quiet"} key={t} aria-pressed={range === t} onClick={() => setRange(t)}>{t}</Button>)}</div>}>
    {error && <div role="alert" className="m-5 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[#efcbd3] bg-[#fff1f4] p-3 text-sm text-[#892d45]"><span>{error}</span><Button onClick={() => setReloadKey((key) => key + 1)}>Retry</Button></div>}
    {loading && !samples && <div role="status" className="p-5 text-sm text-muted">Loading metrics…</div>}
    {samples && !list.length && <Empty title="No samples yet" text="Metrics appear after the first release starts serving."/>}
  </Panel>{samples && list.length > 0 && <div className="grid gap-4 md:grid-cols-2">{cards.map(({ label, value, color, series, second }) => (
    <section key={label} className={`${card} p-5`}><h3 className="text-sm font-bold text-muted">{label}</h3><p className="my-2 text-2xl font-bold">{value}</p><svg viewBox="0 0 320 75" className="block h-24 w-full" preserveAspectRatio="none" role="img" aria-label={`${label} over the last ${range}; latest ${value}`}><path d="M0 20h320M0 42h320M0 64h320" stroke="#e7e5f0" fill="none"/><polyline points={points(series)} stroke={color} strokeWidth="2.5" fill="none" vectorEffect="non-scaling-stroke"/>{second && <polyline points={points(second)} stroke="#7553c2" strokeWidth="2" fill="none" vectorEffect="non-scaling-stroke"/>}</svg><div className="flex justify-between text-xs text-muted"><span>{range} ago</span><span>Now</span></div>{second && <p className="mt-2 text-sm text-muted">Green: received · Purple: sent</p>}</section>
  ))}</div>}</div>;
}

function Account({ model, modal, downloadBackup }: { model: M.Model; modal: (kind: string, item?: string) => void; downloadBackup: (b: M.BackupView) => void }) {
  return <div className="grid gap-5"><div><h1 className="text-3xl font-bold tracking-tight">Account settings</h1><p className="mt-2 text-sm text-muted">Manage the administrator account and full-access API tokens.</p></div><Panel title="Administrator" text="Single-admin account. The API host manages sign-in."><div className="flex flex-wrap gap-2 p-5"><Button onClick={() => modal("password")}>Change password</Button><Button onClick={() => modal("sign-out")}>Sign out</Button><Button onClick={() => modal("sign-out-all")}>Sign out everywhere</Button></div></Panel>
  <Panel title="API tokens" text="Tokens have full administrator access and are shown only once." action={<Button icon="plus" variant="primary" onClick={() => modal("token")}>Create token</Button>}>{model.tokens.length ? <ul className="divide-y divide-line">{model.tokens.map(t => <li key={t.id} className="flex flex-wrap justify-between gap-3 px-5 py-3 text-sm"><div><strong>{t.name}</strong><p className="mt-1 break-words text-muted">{t.prefix} · Created {M.utc(t.time)} · {t.expires ? `Expires ${t.expires} UTC` : "No expiry"} · {t.lastUsed ? `Last used ${M.utc(t.lastUsed)}` : "Never used"}</p></div>{t.revoked ? <Badge>Revoked</Badge> : <Button onClick={() => modal("revoke", t.id)}>Revoke</Button>}</li>)}</ul> : <Empty title="No API tokens" text="Create a named token for an integration that needs full administrator access."/>}</Panel>
  {!!model.archives.length && <Panel title="Retained backup archives" text="These archives remain available for retained persistent data."><ul className="divide-y divide-line">{model.archives.map(b => <li key={b.id} className="flex flex-wrap items-center justify-between gap-2 px-5 py-3 text-sm"><span className="break-all">{b.name} · {b.size} · {M.utc(b.time)}</span><Button onClick={() => downloadBackup(b)}>Download</Button></li>)}</ul></Panel>}</div>;
}

export function ActionDialog({
  action,
  service: s,
  model,
  project,
  env,
  offline,
  close,
  submit,
}: {
  action: Action;
  service?: M.ServiceView;
  model: M.Model;
  project: string;
  env: string;
  offline: boolean;
  close: () => void;
  submit: (data: FormData, mode: string, reveal: (value: string) => void) => Promise<void> | void;
}) {
  const [error, setError] = useState("");
  const [secret, setSecret] = useState("");
  const [type, setType] = useState("web");
  const [source, setSource] = useState("git");
  const [engine, setEngine] = useState("postgresql");
  const [port, setPort] = useState(3000);
  const [name, setName] = useState("");
  const [purge, setPurge] = useState(false);
  const [copied, setCopied] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const kind = action.kind, item = action.item;
  const candidates = model.services.filter(x => x.id !== s?.id && x.project === project && x.env === env);
  const destructive = ["destroy", "restore", "delete-backup", "revoke", "env-delete", "detach", "remove-domain"].includes(kind);
  const input = (label: string, key: string, props: InputHTMLAttributes<HTMLInputElement> = {}, hint?: string) => <Field key={key} label={label} hint={hint}><input name={key} className={control} {...props}/></Field>;
  const check = (label: string, key: string, props: InputHTMLAttributes<HTMLInputElement> = {}) => <label className="flex min-h-11 items-center gap-2 text-sm font-medium"><input name={key} className="size-4 accent-accent" type="checkbox" {...props}/>{label}</label>;
  const selected = s?.releases.find(r => r.id === item);
  const submitForm = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setError("");
    const mode = (e.nativeEvent as SubmitEvent).submitter?.getAttribute("value") || "confirm";
    setSubmitting(true);
    try {
      await submit(new FormData(e.currentTarget), mode, setSecret);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setSubmitting(false);
    }
  };
  if (secret) return <Modal title={kind === "token" ? "Copy your API token" : "Copy your webhook secret"} text="This value is shown once and cannot be read again." onClose={close}><div className="grid gap-4"><p className="text-sm text-muted">Copy it before closing. You will not be able to view it again.</p><code className="break-all rounded-lg bg-canvas p-3 text-sm">{secret}</code><div className="flex flex-wrap justify-end gap-2"><Button onClick={async () => { try { await navigator.clipboard.writeText(secret); setCopied(true) } catch { setError("Clipboard unavailable. Select and copy the value manually.") } }}>{copied ? "Copied" : "Copy value"}</Button><Button variant="primary" onClick={close}>Done</Button></div>{error && <p role="alert" className="text-sm text-[#9a2440]">{error}</p>}</div></Modal>;
  const destroyDisabled = submitting || (kind === "destroy" && (name !== s?.name || (s?.type === "database" && !purge))) || (kind === "attach" && !candidates.length);
  return <Modal title={titles[kind] || kind} text={confirmation[kind]} onClose={close}><form onSubmit={(e) => void submitForm(e)} className="grid gap-4">
    {["new-project", "new-env", "new-service"].includes(kind) && input("Name", "name", { required: true, pattern: "[a-z0-9](?:[a-z0-9\\-]{0,61}[a-z0-9])?", placeholder: kind === "new-env" ? "staging" : kind === "new-service" ? "website" : "my-project", maxLength: 63 }, kind === "new-project" ? "A production environment is created automatically." : "Lowercase letters, numbers and hyphens.")}
    {kind === "new-service" && <>
      <div className="grid gap-3 sm:grid-cols-2"><Field label="Service type"><select className={control} name="type" value={type} onChange={e => { setType(e.target.value); setPort(e.target.value === "web" ? 3000 : 5432); setEngine("postgresql") }}><option value="web">Web</option><option value="database">Database</option></select></Field><Field label="Source"><select className={control} name="source" value={source} onChange={e => setSource(e.target.value)}><option value="git">Git repository</option><option value="image">Container image</option></select></Field></div>
      {source === "git" ? <>{input("Repository URL", "repo", { required: true, type: "url", placeholder: "https://github.com/owner/repo" })}{input("Branch or ref", "ref", { required: true, defaultValue: "main" })}</> : input("Image", "image", { required: true, placeholder: type === "database" ? "postgres:16" : "ghcr.io/owner/service:latest" })}
      {type === "database" && <Field label="Database engine"><select className={control} name="engine" value={engine} onChange={e => { setEngine(e.target.value); setPort(e.target.value === "redis" ? 6379 : ["mysql", "mariadb"].includes(e.target.value) ? 3306 : 5432) }}>{["postgresql", "postgres", "mysql", "mariadb", "redis"].map(x => <option key={x}>{x}</option>)}</select></Field>}
      <div className="grid gap-3 sm:grid-cols-2">{input("Port", "port", { type: "number", min: 1, max: 65535, required: true, value: port, onChange: e => setPort(Number(e.target.value)) })}{input("Replicas", "replicas", { type: "number", min: 1, step: 1, defaultValue: 1, required: true })}</div>
      <details className="rounded-lg border border-line px-3"><summary className="flex min-h-11 cursor-pointer items-center gap-2 text-sm font-semibold"><Icon name="down" size={14}/> Advanced runtime settings</summary><div className="grid gap-3 pb-3">{source === "git" && input("Build path", "path", { placeholder: "." })}{input("Start command", "command", { placeholder: "Use source default" })}{input("Health path", "health", { placeholder: "/health", defaultValue: type === "web" ? "/health" : "" })}{type === "database" && input("Data path", "dataPath", { placeholder: "Use engine default" })}{model.nodes.length > 1 && <Field label="Placement" hint="Automatic chooses the least-loaded online node. Explicit placement can only be changed before the first deploy."><select className={control} name="node" defaultValue=""><option value="">Automatic</option>{model.nodes.filter(n => n.status === "online" && !n.draining).map(n => <option key={n.id} value={n.id}>{n.name}{n.local ? " (control plane)" : ""}</option>)}</select></Field>}</div></details>
    </>}
    {kind === "rollback" && selected && s && <div className="grid gap-3 rounded-lg bg-canvas p-3 text-sm sm:grid-cols-2">{([["Current active", M.active(s)], ["Rollback target", selected]] as const).map(([label, r]) => <div key={label}><h3 className="font-bold">{label}</h3>{r ? <><p className="mt-1 break-all font-mono text-accent">{r.id}</p><p className="mt-1 break-words text-muted">{r.runtime.image || r.runtime.repo} · {r.runtime.replicas} replicas · Port {r.runtime.port}</p><p className="mt-1 text-muted">{r.attachments.length} attachments · sealed env snapshot</p></> : <p className="text-muted">None</p>}</div>)}</div>}
    {kind === "scale" && input("Desired replicas", "replicas", { type: "number", min: 1, step: 1, required: true, defaultValue: s?.runtime.replicas || 1 })}
    {kind === "destroy" && <>{input(`Type ${s?.name} to confirm`, "name", { required: true, value: name, onChange: e => setName(e.target.value), autoComplete: "off" })}{s?.type === "database" && <><p className="rounded-lg bg-[#fff1f4] p-3 text-sm text-[#892d45]">There is no option to keep the volume. Backups are the only way to retain data.</p>{check("Delete persistent data", "purge", { checked: purge, onChange: e => setPurge(e.target.checked) })}</>}</>}
    {kind === "env-set" && <>{input("Key", "key", { required: true, pattern: "[A-Za-z_][A-Za-z_0-9]*", defaultValue: item, placeholder: "DATABASE_URL" })}{input("New value", "value", { type: "password", autoComplete: "off" }, "An empty value is allowed.")}{check("Mark as secret", "secret", { defaultChecked: item ? s?.vars.find(v => v.key === item)?.secret : true })}</>}
    {kind === "env-import" && <><Field label=".env content"><textarea name="content" required className={`${control} min-h-28 font-mono`} autoComplete="off" spellCheck={false} placeholder="KEY=value"/></Field><Field label="Or choose a .env file"><input className={control} type="file" accept=".env,.txt" onChange={async e => { const form = e.currentTarget.form, file = e.currentTarget.files?.[0]; if (!file) return; if (file.size > 262144) { setError("Choose a file smaller than 256 KiB."); return } try { const area = form?.elements.namedItem("content"); if (area instanceof HTMLTextAreaElement) area.value = await file.text() } catch { setError("Could not read the selected file.") } }}/></Field>{check("Mark imported keys as secret", "secret", { defaultChecked: true })}</>}
    {kind === "add-domain" && input("Exact hostname", "host", { required: true, placeholder: "app.example.com" })}
    {kind === "attach" && (candidates.length ? <><Field label="Provider service"><select className={control} name="provider" required>{candidates.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}</select></Field>{input("Env key", "key", { required: true, pattern: "[A-Za-z_][A-Za-z_0-9]*", defaultValue: "DATABASE_URL" })}</> : <p className="text-sm text-muted">No other services exist in this environment.</p>)}
    {kind === "token" && <>{input("Token name", "name", { required: true, maxLength: 100 })}{input("Expiry date (optional, UTC)", "expires", { type: "date", min: new Date(Date.now() + 86400000).toISOString().slice(0, 10) })}<p className="text-sm text-muted">Full administrator access. The token value is shown only once.</p></>}
    {kind === "password" && <>{input("Current password", "current", { required: true, type: "password", autoComplete: "current-password" })}{input("New password", "password", { required: true, type: "password", autoComplete: "new-password", minLength: 8 })}{input("Confirm new password", "confirm", { required: true, type: "password", autoComplete: "new-password" })}</>}
    {item && ["restore", "delete-backup", "env-delete", "detach", "remove-domain"].includes(kind) && <p className="break-all rounded-lg bg-canvas p-3 font-mono text-sm">{s?.backups.find(b => b.id === item)?.name || item}</p>}
    {error && <p role="alert" className="rounded-lg bg-[#fff1f4] p-3 text-sm text-[#892d45]">{error}</p>}
    {offline && <p className="text-sm text-[#892d45]">Offline. Your draft remains open; reconnect to submit.</p>}
    <div className="flex flex-wrap justify-end gap-2 border-t border-line pt-4"><Button onClick={close} disabled={submitting}>Close</Button>{kind === "new-service" && <Button type="submit" value="only" disabled={submitting}>Create only</Button>}<Button variant={destructive ? "danger" : "primary"} type="submit" disabled={destroyDisabled}>{submitting ? "Working…" : kind === "new-service" ? "Create & deploy" : titles[kind]}</Button></div>
  </form></Modal>;
}

export function ConsoleApp() {
  const [model, setModel] = useState<M.Model>(M.emptyModel());
  const [route, setRoute] = useState<RouteState>(() => readRoute());
  const [action, setAction] = useState<Action>();
  const [notice, setNotice] = useState("");
  const [search, setSearch] = useState("");
  const [opFilter, setOpFilter] = useState("All statuses");
  const [opScope, setOpScope] = useState("Environment");
  const [mobile, setMobile] = useState(false);
  const [offline, setOffline] = useState(false);
  const [signedOut, setSignedOut] = useState(false);
  const [signedOutMessage, setSignedOutMessage] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [operationTick, setOperationTick] = useState(0);

  const routeRef = useRef(route);
  const modelRef = useRef(model);
  const scopeRef = useRef("");
  const requestRef = useRef(0);

  useEffect(() => {
    routeRef.current = route;
  }, [route]);

  useEffect(() => {
    modelRef.current = model;
  }, [model]);

  const client = useMemo(() => makeClient(() => {
    const base = apiBaseFromEnv();
    if (typeof window !== "undefined") {
      const returnTo = encodeURIComponent(window.location.href);
      window.location.assign(`${base}/login?return_to=${returnTo}`);
    }
  }), []);
  const applyRoute = useCallback((next: RouteState, mode: "push" | "replace" | "none") => {
    if (typeof window !== "undefined" && mode !== "none") {
      const hash = routeHash(next);
      const url = `${window.location.pathname}${window.location.search}${hash}`;
      if (window.location.hash !== hash) {
        if (mode === "push") window.history.pushState(null, "", url);
        else window.history.replaceState(null, "", url);
      }
    }
    setRoute(next);
  }, []);

  const loadModel = useCallback(async (target: RouteState, mode: "push" | "replace" | "none" = "replace") => {
    const requestId = ++requestRef.current;
    const targetScope = `${target.project ?? ""}|${target.env ?? ""}`;
    const isInitial = !scopeRef.current;
    const scopeChanged = isInitial || targetScope !== scopeRef.current;
    if (isInitial || (scopeChanged && target.project && target.env)) setLoading(true);
    try {
      const session = await client.getSession();
      if (requestId !== requestRef.current) return;
      const projects = await client.list<Project>("/projects", "projects");
      const envLists = await Promise.all(projects.map((project) => client.list<Environment>(`/projects/${encodeURIComponent(project.id)}/environments`, "environments")));
      const projectViews = projects.map((project, index) => M.asProjectView(project, envLists[index] ?? []));
      const project = projectViews.find((item) => item.id === target.project) ?? projectViews[0];
      const env = project?.environments.find((item) => item.id === target.env) ?? project?.environments.find((item) => item.slug === "production") ?? project?.environments[0];
      let services: M.ServiceView[] = [];
      let operations: M.OperationView[] = [];
      let tokens: M.TokenView[] = [];
      let archives: M.BackupView[] = [];
      let nodes: M.NodeView[] = [];
      const rawNodes = await client.list<Node>("/nodes", "nodes").catch(() => [] as Node[]);
      if (requestId !== requestRef.current) return;
      nodes = rawNodes.map(M.mapNode);
      if (project && env) {
        const rawByEnv = await Promise.all(
          project.environments.map(async (environment) => ({
            environmentId: environment.id,
            services: await client.list<Service>(`/environments/${encodeURIComponent(environment.id)}/services`, "services").catch(() => [] as Service[]),
          })),
        );
        if (requestId !== requestRef.current) return;
        const liteById = new Map<string, M.ServiceView>();
        for (const entry of rawByEnv) {
          for (const raw of entry.services) liteById.set(raw.id, mapServiceLite(raw));
        }
        const currentRaw = rawByEnv.find((entry) => entry.environmentId === env.id)?.services ?? [];
        services = await Promise.all(currentRaw.map(async (raw) => {
          const [releases, envResp, domains, attachments, backups, webhook] = await Promise.all([
            client.list<Release>(`/services/${encodeURIComponent(raw.id)}/releases`, "releases").catch(() => [] as Release[]),
            client.get<{ env?: EnvVar[] }>(`/services/${encodeURIComponent(raw.id)}/env`).catch(() => ({ env: [] as EnvVar[] })),
            client.list<Domain>(`/services/${encodeURIComponent(raw.id)}/domains`, "domains").catch(() => [] as Domain[]),
            client.list<{ id: string; provider_id: string; env_key: string }>(`/services/${encodeURIComponent(raw.id)}/attachments`, "attachments").catch(() => []),
            raw.type === "database" ? client.list<Backup>(`/services/${encodeURIComponent(raw.id)}/backups`, "backups").catch(() => [] as Backup[]) : Promise.resolve([] as Backup[]),
            raw.source === "git" ? client.get<WebhookInfo>(`/services/${encodeURIComponent(raw.id)}/webhook`).catch(() => null) : Promise.resolve(null),
          ]);
          return M.mapService(raw, { releases, vars: envResp.env ?? [], domains, attachments, backups, webhook }, client.baseUrl);
        }));
        if (requestId !== requestRef.current) return;
        const rawOperations = await client.list<Operation>("/operations", "operations", new URLSearchParams({ project_id: project.id })).catch(() => [] as Operation[]);
        const serviceMap = new Map(liteById);
        for (const service of services) serviceMap.set(service.id, service);
        operations = rawOperations.map((operation) => M.mapOperation(operation, serviceMap)).sort((a, b) => b.time - a.time);
        try {
          const tokenResp = await client.get<{ tokens?: APIToken[] }>("/auth/tokens");
          tokens = (tokenResp.tokens ?? []).map(M.mapToken);
        } catch {
          tokens = [];
        }
        try {
          const backups = await client.list<Backup>("/backups", "backups");
          archives = backups.map(M.mapBackup);
        } catch {
          archives = [];
        }
      }
      if (requestId !== requestRef.current) return;
      const resolved: RouteState = {
        ...target,
        project: project?.id,
        env: env?.id,
      };
      setModel({ projects: projectViews, services, operations, tokens, archives, nodes, admin: session.admin?.username ?? "" });
      const nextMode = mode === "push" ? "push" : mode === "replace" ? "replace" : "none";
      if (nextMode !== "none") applyRoute(resolved, nextMode);
      else if (resolved.project !== routeRef.current.project || resolved.env !== routeRef.current.env) applyRoute(resolved, "replace");
      else setRoute(resolved);
      scopeRef.current = `${project?.id ?? ""}|${env?.id ?? ""}`;
      setLoadError("");
      setOffline(false);
      setLoading(false);
    } catch (err) {
      if (requestId !== requestRef.current) return;
      if (isOfflineError(err)) setOffline(true);
      setLoadError(errorText(err));
      setLoading(false);
    }
  }, [applyRoute, client]);

  useEffect(() => {
    void loadModel(readRoute(), "replace");
    const onRoute = () => {
      const next = readRoute();
      setSearch("");
      setAction(undefined);
      setMobile(false);
      const scope = `${next.project ?? ""}|${next.env ?? ""}`;
      if (scope !== scopeRef.current) void loadModel(next, "none");
      else setRoute(next);
    };
    const network = () => {
      setOffline(!navigator.onLine);
      if (navigator.onLine) void loadModel(routeRef.current, "none");
    };
    window.addEventListener("popstate", onRoute);
    window.addEventListener("hashchange", onRoute);
    window.addEventListener("online", network);
    window.addEventListener("offline", network);
    return () => {
      window.removeEventListener("popstate", onRoute);
      window.removeEventListener("hashchange", onRoute);
      window.removeEventListener("online", network);
      window.removeEventListener("offline", network);
    };
  }, [loadModel]);

  const project = model.projects.find((item) => item.id === route.project) ?? model.projects[0];
  const env = project?.environments.find((item) => item.id === route.env) ?? project?.environments.find((item) => item.slug === "production") ?? project?.environments[0];
  const services = model.services.filter((item) => item.project === project?.id && item.env === env?.id);
  const service = services.find((item) => item.id === route.service);
  const envOperations = model.operations.filter((item) => item.env === env?.id && (!project || item.project === project.id));
  const projectOperations = model.operations.filter((item) => !project || item.project === project.id);
  const operation = operationTick >= 0 ? envOperations.find((item) => item.id === route.item) ?? model.operations.find((item) => item.id === route.item) : undefined;
  const release = service?.releases.find((item) => item.id === route.item);
  const serviceById = useMemo(() => new Map(model.services.map((item) => [item.id, item])), [model.services]);
  const operationFor = (target: M.ServiceView) => envOperations.find((item) => item.service === target.id && M.busy(item));
  const statusOf = (target: M.ServiceView) => {
    const activeOperation = operationFor(target);
    if (activeOperation) {
      if (activeOperation.rawKind === "destroy") return "Destroying";
      if (activeOperation.rawKind === "rollback") return "Rolling back";
      if (["restart", "config_change", "restore"].includes(activeOperation.rawKind)) return "Restarting";
      return "Deploying";
    }
    if (target.active) return "Live";
    if (target.releases.some((item) => item.status === "Failed")) return "Failed";
    return "Not deployed";
  };

  useEffect(() => {
    if (route.service && !service && route.view !== "operation" && route.view !== "account" && model.operations.some((item) => item.service === route.service && item.rawKind === "destroy" && item.status === "Succeeded")) {
      const next: RouteState = { project: project?.id, env: env?.id, view: "services" };
      applyRoute(next, "replace");
      setNotice("Service destroyed. Backup archives were retained.");
    }
  }, [applyRoute, env?.id, model.operations, project?.id, route, service]);

  const activeKey = model.operations.filter(M.busy).map((item) => item.id).sort().join(",");
  useEffect(() => {
    if (!activeKey || !project?.id) return;
    let cancelled = false;
    const poll = async () => {
      try {
        const rawOperations = await client.list<Operation>("/operations", "operations", new URLSearchParams({ project_id: project.id }));
        if (cancelled) return;
        const previousActive = new Set(modelRef.current.operations.filter(M.busy).map((item) => item.id));
        const liteMap = new Map(modelRef.current.services.map((item) => [item.id, item]));
        const mapped = rawOperations.map((item) => M.mapOperation(item, liteMap)).sort((a, b) => b.time - a.time);
        const stillActive = new Set(mapped.filter(M.busy).map((item) => item.id));
        const ended = [...previousActive].some((id) => !stillActive.has(id));
        setModel((previous) => ({ ...previous, operations: mapped }));
        if (ended) {
          setOperationTick((tick) => tick + 1);
          void loadModel(routeRef.current, "none");
        }
      } catch {
        // keep the last known operation list; offline/error state is handled by explicit requests
      }
    };
    void poll();
    const timer = window.setInterval(poll, 1500);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [activeKey, client, loadModel, project?.id]);

  const go = (change: Partial<RouteState>) => {
    const next: RouteState = {
      project: project?.id,
      env: env?.id,
      service: "",
      view: "services",
      item: "",
      ...change,
    };
    const needsLoad = next.project !== project?.id || next.env !== env?.id;
    applyRoute(next, "push");
    setMobile(false);
    if (needsLoad) void loadModel(next, "none");
  };

  const openOp = (target: M.OperationView) => {
    const next: RouteState = {
      project: target.project || project?.id,
      env: target.env || env?.id,
      service: target.service,
      view: "operation",
      item: target.id,
    };
    const needsLoad = next.project !== project?.id || next.env !== env?.id;
    applyRoute(next, "push");
    if (needsLoad) void loadModel(next, "none");
  };

  const openService = (target: M.ServiceView, view = "overview") => go({ service: target.id, view });
  const modal = (kind: string, item?: string) => setAction({ kind, item });
  const refreshCurrent = useCallback(() => loadModel(routeRef.current, "none"), [loadModel]);

  const openOperationResult = async (raw: Operation | undefined, fallbackService?: M.ServiceView) => {
    const operationRaw = raw;
    if (operationRaw) {
      const next: RouteState = {
        project: operationRaw.project_id || project?.id,
        env: operationRaw.environment_id || env?.id,
        service: operationRaw.service_id || fallbackService?.id,
        view: "operation",
        item: operationRaw.id,
      };
      setAction(undefined);
      await loadModel(next, "push");
      return;
    }
    if (fallbackService) {
      await loadModel({ ...routeRef.current, service: fallbackService.id }, "push");
    }
  };

  const openOperationById = async (operationId: string, fallbackService?: M.ServiceView) => {
    try {
      const raw = await client.get<Operation>(`/operations/${encodeURIComponent(operationId)}`);
      await openOperationResult(raw, fallbackService);
    } catch {
      if (fallbackService) {
        const next: RouteState = { ...routeRef.current, service: fallbackService.id, view: "operation", item: operationId };
        await loadModel(next, "push");
      }
    }
  };

  const retry = (target: M.OperationView) => {
    if (offline) {
      setNotice("Offline. Reconnect and retry.");
      return;
    }
    void client.post<Operation>(`/operations/${encodeURIComponent(target.id)}/retry`, {})
      .then((created) => openOperationResult(created))
      .catch((err) => setNotice(errorText(err)));
  };

  const backFromOp = () => {
    if (service) openService(service, "operations");
    else go({ view: "operations" });
  };

  const downloadBackup = (backup: M.BackupView) => {
    const anchor = document.createElement("a");
    anchor.href = client.downloadPath(backup.id);
    anchor.download = backup.name;
    anchor.rel = "noopener";
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
  };

  const finishSession = (message: string) => {
    setAction(undefined);
    setSignedOutMessage(message);
    setSignedOut(true);
  };

  const submit = async (data: FormData, mode: string, reveal: (value: string) => void) => {
    const str = (key: string) => String(data.get(key) ?? "").trim();
    const fail = (message: string): never => { throw new Error(message); };
    const kind = action?.kind ?? "", item = action?.item;
    if (offline && !["sign-out", "sign-out-all"].includes(kind)) fail("Network unavailable. Reconnect and submit again.");
    if (kind === "new-project" || kind === "new-env") {
      const name = str("name");
      if (!M.validSlug(name)) fail("Name: use lowercase letters, numbers and hyphens, with no leading or trailing hyphen.");
      if (kind === "new-project" ? model.projects.some((p) => p.slug === name) : project?.environments.some((e) => e.slug === name || e.name.toLowerCase() === name)) fail("Name: already exists in this scope.");
      if (kind === "new-project") {
        const created = await client.post<Project>("/projects", { name });
        const envs = await client.list<Environment>(`/projects/${encodeURIComponent(created.id)}/environments`, "environments");
        setAction(undefined);
        await loadModel({ project: created.id, env: envs[0]?.id, view: "services" }, "push");
        return;
      }
      if (!project) fail("No project selected.");
      const created = await client.post<Environment>(`/projects/${encodeURIComponent(project!.id)}/environments`, { name });
      setAction(undefined);
      await loadModel({ project: project!.id, env: created.id, view: "services" }, "push");
      return;
    }
    if (kind === "new-service") {
      if (!project || !env) fail("No environment selected.");
      const name = str("name"), type = str("type"), source = str("source");
      if (!M.validSlug(name)) fail("Name: use a valid hostname label.");
      if (services.some((s) => s.name === name)) fail("Name: a service with this name already exists.");
      if (source === "git" && !/^https?:\/\/[^\s]+$/i.test(str("repo"))) fail("Repository URL: enter a valid HTTP or HTTPS URL.");
      const health = str("health");
      if (health && !health.startsWith("/")) fail("Health path: enter a path starting with /.");
      const payload = {
        name,
        type,
        source,
        image: source === "image" ? str("image") : "",
        repo_url: source === "git" ? str("repo") : "",
        git_ref: source === "git" ? str("ref") || "main" : "",
        build_path: source === "git" ? str("path") : "",
        start_cmd: str("command"),
        container_port: Number(str("port")),
        health_path: health,
        replicas: Number(str("replicas")),
        engine: type === "database" ? str("engine") : "",
        data_path: type === "database" ? str("dataPath") : "",
        node_id: str("node") || undefined,
      };
      const created = await client.post<Service>(`/environments/${encodeURIComponent(env!.id)}/services`, payload);
      if (mode === "only") {
        setAction(undefined);
        await loadModel({ project: project!.id, env: env!.id, service: created.id, view: "overview" }, "push");
        return;
      }
      const operation = await client.post<Operation>(`/services/${encodeURIComponent(created.id)}/deploy`, {});
      setAction(undefined);
      await loadModel({ project: project!.id, env: env!.id, service: created.id, view: "operation", item: operation.id }, "push");
      return;
    }
    if (kind === "token") {
      const expiresRaw = str("expires");
      const body: { name: string; expires_at?: string } = { name: str("name") };
      if (expiresRaw) body.expires_at = `${expiresRaw}T23:59:59Z`;
      const created = await client.post<{ token: string; api_token: APIToken }>("/auth/tokens", body);
      await refreshCurrent();
      reveal(created.token);
      return;
    }
    if (kind === "revoke") {
      await client.delete(`/auth/tokens/${encodeURIComponent(item ?? "")}`);
      setAction(undefined);
      await refreshCurrent();
      setNotice("API token revoked.");
      return;
    }
    if (kind === "password") {
      if (str("password") !== str("confirm")) fail("New password confirmation does not match.");
      await client.post("/auth/password", { current_password: str("current"), new_password: str("password") });
      finishSession("Password changed. Sign in again.");
      return;
    }
    if (kind === "sign-out") {
      await client.post("/auth/logout");
      finishSession("You’re signed out.");
      return;
    }
    if (kind === "sign-out-all") {
      await client.post("/auth/logout-all");
      finishSession("You’re signed out everywhere.");
      return;
    }
    if (kind === "cancel") {
      if (operation && !M.canCancel(operation)) fail("409 Conflict · The operation already reached its commit point. Close and refresh its status.");
      await client.post<Operation>(`/operations/${encodeURIComponent(item ?? "")}/cancel`, {});
      setAction(undefined);
      await refreshCurrent();
      return;
    }
    const currentService = service;
    if (!currentService) fail("Service unavailable.");
    if (["deploy", "rollback", "scale", "destroy", "restore", "env-set", "env-delete", "env-import", "attach", "detach"].includes(kind) && operationFor(currentService!)) fail("409 Conflict · Another operation is already running for this service. Your draft is still here.");
    if (kind === "deploy") {
      const created = await client.post<Operation>(`/services/${encodeURIComponent(currentService!.id)}/deploy`, {});
      await openOperationResult(created, currentService);
      return;
    }
    if (kind === "rollback") {
      const created = await client.post<Operation>(`/services/${encodeURIComponent(currentService!.id)}/rollback`, { release_id: item });
      await openOperationResult(created, currentService);
      return;
    }
    if (kind === "scale") {
      const created = await client.post<Operation>(`/services/${encodeURIComponent(currentService!.id)}/scale`, { replicas: Number(str("replicas")) });
      await openOperationResult(created, currentService);
      return;
    }
    if (kind === "destroy") {
      if (str("name") !== currentService!.name || (currentService!.type === "database" && !data.has("purge"))) fail("Confirm the exact service name and persistent data deletion.");
      const created = await client.request<Operation>("DELETE", `/services/${encodeURIComponent(currentService!.id)}`, { purge_data: data.has("purge") });
      await openOperationResult(created, currentService);
      return;
    }
    if (kind === "restore") {
      const created = await client.post<Operation>(`/backups/${encodeURIComponent(item ?? "")}/restore`, {});
      await openOperationResult(created, currentService);
      return;
    }
    if (kind === "delete-backup") {
      await client.delete(`/backups/${encodeURIComponent(item ?? "")}`);
      setAction(undefined);
      await refreshCurrent();
      return;
    }
    if (kind === "env-set" || kind === "env-import") {
      const entries = kind === "env-set" ? [str("key")] : str("content").split(/\r?\n/).flatMap((line) => {
        const clean = line.trim();
        if (!clean || clean.startsWith("#")) return [];
        const parsed = /^(?:export\s+)?([A-Za-z_]\w*)\s*=/.exec(clean);
        if (!parsed) fail("Import requires KEY=value on every non-comment line. No values were saved.");
        return parsed ? [parsed[1]] : [];
      });
      if (!entries.length || entries.some((key) => !M.validKey(key))) fail("Use one or more valid env keys, such as DATABASE_URL.");
      if (currentService!.attachments.some((attachment) => entries.includes(attachment.key))) fail("409 Conflict · A key is already provided by an attachment.");
      if (kind === "env-set") {
        const response = await client.put<{ operation_id?: string }>(`/services/${encodeURIComponent(currentService!.id)}/env`, { key: str("key"), value: str("value"), secret: data.has("secret"), restart: true });
        setAction(undefined);
        if (response.operation_id) await openOperationById(response.operation_id, currentService);
        else await refreshCurrent();
        return;
      }
      const response = await client.post<{ operation_id?: string }>(`/services/${encodeURIComponent(currentService!.id)}/env/import`, { dotenv: str("content"), secret: data.has("secret"), restart: true });
      setAction(undefined);
      if (response.operation_id) await openOperationById(response.operation_id, currentService);
      else await refreshCurrent();
      return;
    }
    if (kind === "env-delete") {
      const response = await client.request<{ operation_id?: string }>("DELETE", `/services/${encodeURIComponent(currentService!.id)}/env/${encodeURIComponent(item ?? "")}?restart=true`);
      setAction(undefined);
      if (response.operation_id) await openOperationById(response.operation_id, currentService);
      else await refreshCurrent();
      return;
    }
    if (kind === "add-domain") {
      const host = str("host").toLowerCase();
      if (!host.includes(".") || !host.split(".").every(M.validSlug) || host.length > 253) fail("Hostname: use an exact hostname such as app.example.com. Wildcards are not supported.");
      if (services.some((s) => s.domains.some((d) => d.host === host))) fail("409 Conflict · This hostname is already assigned.");
      await client.post(`/services/${encodeURIComponent(currentService!.id)}/domains`, { hostname: host });
      setAction(undefined);
      await refreshCurrent();
      return;
    }
    if (kind === "remove-domain") {
      await client.delete(`/services/${encodeURIComponent(currentService!.id)}/domains/${encodeURIComponent(item ?? "")}`);
      setAction(undefined);
      await refreshCurrent();
      return;
    }
    if (kind === "attach") {
      const key = str("key"), provider = str("provider");
      if (!M.validKey(key)) fail("Env key: enter a valid key such as DATABASE_URL.");
      if (currentService!.vars.some((variable) => variable.key === key) || currentService!.attachments.some((attachment) => attachment.key === key)) fail("409 Conflict · This env key is already in use.");
      await client.post(`/services/${encodeURIComponent(currentService!.id)}/attach`, { provider_id: provider, env_key: key });
      setAction(undefined);
      await refreshCurrent();
      setNotice("Service attached.");
      return;
    }
    if (kind === "detach") {
      const attachment = currentService!.attachments.find((entry) => entry.key === item);
      if (!attachment) fail("Attachment not found.");
      await client.delete(`/services/${encodeURIComponent(currentService!.id)}/attach/${encodeURIComponent(attachment!.id)}`);
      setAction(undefined);
      await refreshCurrent();
      setNotice("Service detached.");
      return;
    }
    if (kind === "rotate") {
      const rotated = await client.post<WebhookInfo>(`/services/${encodeURIComponent(currentService!.id)}/webhook/rotate`, { ref: currentService!.runtime.ref || undefined });
      await refreshCurrent();
      reveal(rotated.secret ?? "");
    }
  };

  if (signedOut) {
    const loginUrl = `${client.baseUrl}/login`;
    return <main className="grid min-h-dvh place-items-center p-6"><section className={`${card} w-full max-w-md p-8`}><div className="mb-6 inline-grid size-11 place-items-center rounded-xl bg-accent text-white"><Icon name="logo" size={25}/></div><h1 className="text-2xl font-bold">You’re signed out</h1><p className="my-4 text-sm text-muted">{signedOutMessage || "Sign in again through the API host to continue."}</p><Button variant="primary" onClick={() => window.location.assign(loginUrl)}>Sign in again</Button></section></main>;
  }
  if (loading && model.projects.length === 0) {
    return <main className="grid min-h-dvh place-items-center p-6"><section className={`${card} w-full max-w-md p-8`}><div className="mb-6 inline-grid size-11 place-items-center rounded-xl bg-accent text-white"><Icon name="logo" size={25}/></div><h1 className="text-2xl font-bold">Loading Console</h1><p className="my-4 text-sm text-muted">Connecting to the control plane…</p></section></main>;
  }
  if (loadError && model.projects.length === 0) {
    return <main className="grid min-h-dvh place-items-center p-6"><section className={`${card} w-full max-w-md p-8`}><div className="mb-6 inline-grid size-11 place-items-center rounded-xl bg-accent text-white"><Icon name="logo" size={25}/></div><h1 className="text-2xl font-bold">Console unavailable</h1><p role="alert" className="my-4 text-sm text-muted">{loadError}</p><Button variant="primary" onClick={() => void loadModel(routeRef.current, "replace")}>Retry</Button></section></main>;
  }

  const scopes = opScope === "Project" ? projectOperations : envOperations;
  const visibleOps = (service && route.view === "operations" ? envOperations.filter((item) => item.service === service.id) : scopes).filter((item) => opFilter === "All statuses" || item.status === opFilter);
  const visibleServices = services.filter((item) => `${item.name} ${item.type} ${item.runtime.source} ${statusOf(item)}`.toLowerCase().includes(search.trim().toLowerCase()));
  const activeCount = services.filter((item) => item.active).length;
  const runningCount = envOperations.filter(M.busy).length;
  const overview = !service && route.view === "services";
  const displayEnv = env?.slug || env?.name || "";
  const selectedReleaseOperation = release ? model.operations.find((item) => item.target === release.id) : undefined;

  const mainContent = () => {
    if (loading && project && env) {
      return <section className={`${card} w-full`}><div role="status" className="p-8 text-sm text-muted">Loading {project.name} · {displayEnv}…</div></section>;
    }
    if (route.view === "nodes") return <NodesView client={client} nodes={model.nodes} refresh={refreshCurrent} notice={setNotice}/>;
    if (!project) {
      return <div className="grid gap-5">
        <div><div className="mb-1.5 flex items-center gap-2 text-xs font-bold tracking-[.14em] text-muted uppercase"><Icon name="folder" size={15}/> Project</div><h1 className="break-all text-[34px] leading-tight font-bold tracking-[-.05em]">Workspace</h1><p className="mt-1.5 text-sm text-muted">Create a project to start deploying services.</p></div>
        <div className={card}><Empty title="No projects yet" text="Create a project to get started. A production environment is created automatically." action={<Button variant="primary" icon="plus" onClick={() => modal("new-project")}>Create project</Button>}/></div>
      </div>;
    }
    if (route.view === "account") return <Account model={model} modal={modal} downloadBackup={downloadBackup}/>;
    if (route.view === "operation") {
      if (!route.item) return <div className={card}><Empty title="This view is unavailable" text="The operation link is incomplete." action={<Button onClick={() => go({ service: "", view: "operations" })}>Back to operations</Button>}/></div>;
      return <OperationDetailRoute
        key={route.item}
        client={client}
        operationId={route.item}
        initial={operation}
        serviceById={serviceById}
        back={backFromOp}
        retry={retry}
        cancel={() => modal("cancel", route.item)}
        openRelease={(op) => service && go({ service: service.id, view: "release", item: op.target || "" })}
        environment={() => go({ service: "", view: "services", item: "" })}
        onTerminal={refreshCurrent}
      />;
    }
    if (route.view === "release") {
      if (!service || !release) return <div className={card}><Empty title="This view is unavailable" text="The service or release may no longer exist." action={<Button onClick={() => go({ service: "", view: "services", item: "" })}>Back to services</Button>}/></div>;
      return <ReleaseDetail client={client} service={service} release={release} back={() => openService(service, "releases")} rollback={() => modal("rollback", release.id)} operation={selectedReleaseOperation} track={openOp}/>;
    }
    if (route.service && !service) {
      return <div className={card}><Empty title="This view is unavailable" text="The service may have been destroyed or the link is stale." action={<Button onClick={() => go({ service: "", view: "services", item: "" })}>Back to services</Button>}/></div>;
    }
    if (service) {
      return <>
        <div className="mb-5 flex flex-wrap items-center justify-between gap-4"><div className="flex items-center gap-3"><Tile icon={service.type === "database" ? "database" : "globe"}/><div><h1 className="break-all text-[30px] leading-tight font-bold tracking-[-.04em]">{service.name}</h1><p className="mt-1 text-sm text-muted">{service.type === "database" ? "Database service" : "Web service"} · {displayEnv}</p></div><Badge>{statusOf(service)}</Badge></div><div className="flex flex-wrap gap-2"><Button icon="layers" onClick={() => modal("scale")}>Scale</Button><Button variant="primary" icon="play" onClick={() => operationFor(service) ? openOp(operationFor(service)!) : modal("deploy")}>{operationFor(service) ? "Track operation" : "Deploy"}</Button></div></div>
        <div aria-label="Service views" role="tablist" className="mb-5 flex flex-wrap gap-x-4 border-b border-line">{serviceTabs.filter(t => t !== "Backups" || service.type === "database").map(tab => <button key={tab} role="tab" aria-selected={route.view === tab.toLowerCase()} aria-current={route.view === tab.toLowerCase() ? "page" : undefined} onClick={() => openService(service, tab.toLowerCase())} className={`min-h-11 border-b-2 px-1 text-sm font-semibold ${route.view === tab.toLowerCase() ? "border-accent text-accent" : "border-transparent text-muted hover:text-ink"}`}>{tab}</button>)}</div>
        {route.view === "operations" ? <><OperationFilters filter={opFilter} setFilter={setOpFilter}/><OperationList operations={visibleOps} open={openOp}/></> : <ServiceView key={`${service.id}-${route.view}`} client={client} s={service} view={route.view} model={model} status={statusOf(service)} operation={operationFor(service)} modal={modal} openOp={openOp} retry={retry} openRelease={r => go({ service: service.id, view: "release", item: r.id })} openTab={v => openService(service, v)} verifyDomain={(d) => { void client.post(`/services/${encodeURIComponent(service.id)}/domains/${encodeURIComponent(d.id)}/verify`, {}).then(() => refreshCurrent()).catch((err) => setNotice(errorText(err))); }} createBackup={() => { void client.post<Backup>(`/services/${encodeURIComponent(service.id)}/backups`, {}).then(() => refreshCurrent()).catch((err) => setNotice(errorText(err))); }} downloadBackup={downloadBackup} notice={setNotice} offline={offline}/>}
      </>;
    }
    return <>
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div><div className="mb-1.5 flex items-center gap-2 text-xs font-bold tracking-[.14em] text-muted uppercase"><Icon name="folder" size={15}/> Project</div><h1 className="break-all text-[34px] leading-tight font-bold tracking-[-.05em]">{project.name}</h1><p className="mt-1.5 text-sm text-muted">Manage services and operations in this project.</p></div>
        <div className="flex flex-wrap items-center gap-2.5"><label className="flex items-center gap-2 rounded-lg border border-line bg-white px-3 text-sm font-semibold"><span className={`size-2 shrink-0 rounded-full ${displayEnv === "production" ? "bg-[#26986b]" : "bg-[#8b6fd6]"}`}/><span className="sr-only">Environment</span><select aria-label="Environment" value={env?.id ?? ""} onChange={e => e.target.value === "__new" ? modal("new-env") : go({ env: e.target.value, view: route.view })} className="min-h-[42px] max-w-[10rem] cursor-pointer bg-transparent pr-1 text-ink">{project.environments.map(e => <option key={e.id} value={e.id}>{e.slug || e.name}</option>)}<option value="__new">+ New environment</option></select></label><Button variant="primary" icon="plus" onClick={() => modal("new-service")}>New service</Button></div>
      </div>
      <nav aria-label="Environment views" className="mt-4 mb-5 flex gap-5 border-b border-line">
        {[["box", "Services", "services"], ["activity", "Operations", "operations"]].map(([icon, label, view]) => <button key={view} onClick={() => { setOpScope("Environment"); go({ view }) }} aria-current={route.view === view ? "page" : undefined} className={`flex min-h-11 items-center gap-2 border-b-2 px-1 text-sm font-bold ${route.view === view ? "border-accent text-accent" : "border-transparent text-muted hover:text-ink"}`}><Icon name={icon} size={16}/>{label}{view === "services" && <span className="rounded-md bg-[#efebfa] px-1.5 py-0.5 text-xs text-[#56477b]">{services.length}</span>}</button>)}
      </nav>
      {overview ? <>
        <section className="relative isolate mb-5 flex min-h-[116px] items-center overflow-hidden rounded-xl border border-[#e3d9fa] bg-gradient-to-r from-[#f2ecff] via-[#f1eaff] to-[#eae1ff] px-5 py-4 sm:px-6"><FleetArt/><div className="relative flex min-w-0 items-start gap-3.5"><span className="mt-0.5 grid size-10 shrink-0 place-items-center rounded-xl border border-[#dfd3fc] bg-[#e9deff] text-[#5f43c7]"><Icon name="layers" size={21}/></span><div><p className="text-xs font-bold tracking-[.13em] text-[#5a45a3] uppercase">Environment overview</p><h2 className="mt-0.5 break-all text-xl font-bold tracking-[-.025em]">{displayEnv}</h2><div className="mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm font-medium text-[#51436e]"><span className="inline-flex items-center gap-1.5"><span className="size-1.5 rounded-full bg-[#23875e]"/>{activeCount} serving</span><span className="inline-flex items-center gap-1.5"><span className="size-1.5 rounded-full bg-[#7654dc]"/>{runningCount} {runningCount === 1 ? "operation" : "operations"} in progress</span></div></div></div></section>
        <section className={`${card} mb-5`}>
          <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-3"><div><h2 className="text-lg font-bold tracking-[-.02em]">Services</h2><p className="text-sm text-muted">Services provisioned in {displayEnv}.</p></div><label className="relative block w-full sm:w-[212px]"><span className="sr-only">Find a service</span><Icon name="search" size={16} className="pointer-events-none absolute top-3.5 left-3 text-muted"/><input value={search} onChange={e => setSearch(e.target.value)} placeholder="Find a service…" className={`${control} pl-9`}/></label></div>
          {visibleServices.length ? <div role="table" aria-label="Services" className="border-t border-line"><div role="row" className="hidden grid-cols-[minmax(0,1.4fr)_minmax(0,1.08fr)_minmax(0,.9fr)_minmax(0,.65fr)_minmax(0,.8fr)_22px] gap-2 border-b border-line bg-[#faf9fd] px-5 py-2.5 text-sm font-semibold text-muted md:grid">{["Service", "Status", "Source", "Replicas", "Last release"].map(x => <span role="columnheader" key={x}>{x}</span>)}<span role="columnheader" className="sr-only">Open</span></div>
            <div className="divide-y divide-line">{visibleServices.map((s, i) => <div role="row" key={s.id} className="relative grid min-h-[61px] grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-2 px-5 py-2 hover:bg-[#faf9ff] md:grid-cols-[minmax(0,1.4fr)_minmax(0,1.08fr)_minmax(0,.9fr)_minmax(0,.65fr)_minmax(0,.8fr)_22px]">
              <div role="cell" className="flex min-w-0 items-center gap-2.5"><Tile icon={s.type === "database" ? "database" : "globe"} color={colors[i % 4]}/><span className="min-w-0"><button onClick={() => openService(s)} className="block max-w-full truncate text-left text-sm font-bold after:absolute after:inset-0">{s.name}</button><span className="block text-xs font-medium text-muted">{s.type === "database" ? "Database service" : "Web service"}</span></span></div>
              <div role="cell"><Badge>{statusOf(s)}</Badge></div><div role="cell" className="flex min-w-0 items-center gap-1.5 text-sm text-muted"><Icon name={s.runtime.source === "git" ? "branch" : "box"} size={15}/>{s.runtime.source === "git" ? "Git" : "Image"}</div>
              <div role="cell" className="font-mono text-sm text-muted max-md:hidden">{s.active ? M.active(s)?.runtime.replicas || 1 : 0}<span className="px-1 text-[#77738b]">/</span>{M.desired(s)?.runtime.replicas || s.runtime.replicas}</div>
              <div role="cell" className="text-sm text-muted">{M.active(s) ? <time title={M.utc(M.active(s)!.time)}>{M.relative(M.active(s)!.time)}</time> : "—"}</div><div role="cell" className="max-md:hidden"><Icon name="chevron" className="text-muted" size={16}/></div>
            </div>)}</div></div> : <Empty title={search ? "No matching services" : "No services yet"} text={search ? "Try a different name, source or status." : "Create a web or database service to get started in this environment."} action={<Button icon={search ? "x" : "plus"} onClick={() => search ? setSearch("") : modal("new-service")}>{search ? "Clear search" : "New service"}</Button>}/>}
          <div className="border-t border-line px-5 py-2.5 text-sm text-muted">{visibleServices.length} {visibleServices.length === 1 ? "service" : "services"}{search && ` of ${services.length}`}</div>
        </section>
        <OperationList operations={envOperations.slice(0, 3)} open={openOp} all={() => { setOpScope("Environment"); go({ view: "operations" }) }}/>
      </> : route.view === "operations" ? <><OperationFilters filter={opFilter} setFilter={setOpFilter} scope={opScope} setScope={setOpScope}/><OperationList operations={visibleOps} open={openOp}/></> : <Empty title="This view is unavailable" text="The service, release or operation may no longer exist." action={<Button onClick={() => go({})}>Back to services</Button>}/>}
    </>;
  };

  return <div className="min-h-dvh lg:grid lg:grid-cols-[240px_minmax(0,1fr)]">
    {mobile && <button aria-label="Close navigation" className="fixed inset-0 z-20 bg-[#191533]/45 lg:hidden" onClick={() => setMobile(false)}/>}
    <aside aria-label="Console navigation" className={`${mobile ? "fixed inset-y-0 left-0 z-30 flex w-[240px]" : "hidden lg:flex"} sticky top-0 h-dvh flex-col border-r border-line bg-[#fdfcff]`}>
      <div className="flex h-[69px] shrink-0 items-center gap-3 border-b border-line px-5"><span className="grid size-9 place-items-center rounded-[10px] bg-accent text-white shadow-sm"><Icon name="logo" size={23}/></span><span className="text-[21px] font-bold tracking-[-.045em]">Flotilla</span><span className="rounded-md border border-[#e6defa] bg-[#f3edff] px-1.5 py-0.5 font-mono text-xs font-medium text-[#5d43bb]">v1.0</span></div>
      <div className="min-h-0 flex-1 overflow-auto px-3 pt-5">
        <p className="px-3 pb-2 text-xs font-bold tracking-[.13em] text-muted uppercase">Workspace</p>
        <nav aria-label="Workspace" className="grid gap-1">
          {[["grid", "Projects", "services"], ["activity", "Operations", "operations"], ["layers", "Nodes", "nodes"]].map(([icon, label, view]) => <button key={label} aria-current={route.view === view && !service ? "page" : undefined} onClick={() => { setOpScope("Project"); go({ view }) }} className={`flex min-h-11 items-center gap-3 rounded-lg px-3 text-left text-sm font-semibold ${!service && route.view === view ? "bg-[#eee9ff] text-[#5138bf]" : "text-muted hover:bg-[#f2eff9]"}`}><Icon name={icon} size={17}/>{label}</button>)}
        </nav>
        <div className="mt-6 flex items-center justify-between px-3"><p className="text-xs font-bold tracking-[.13em] text-muted uppercase">Projects</p><Button icon="plus" variant="quiet" className="-mr-2 px-0!" aria-label="Create project" onClick={() => modal("new-project")}/></div>
        <nav aria-label="Projects" className="grid gap-1">{model.projects.map((p, i) => <button key={p.id} aria-current={project?.id === p.id && route.view !== "account" ? "location" : undefined} onClick={() => { setOpScope("Environment"); const firstEnv = p.environments.find((item) => item.slug === "production") ?? p.environments[0]; go({ project: p.id, env: firstEnv?.id, view: "services" }) }} className={`flex min-h-11 w-full items-center gap-2.5 rounded-lg px-3 text-left text-sm ${project?.id === p.id && route.view !== "account" ? "bg-[#f1edff] font-bold text-[#5138bf]" : "font-medium text-muted hover:bg-[#f2eff9]"}`}><span className={`grid size-6 shrink-0 place-items-center rounded-md ${["bg-[#e5dcff] text-[#6649cc]", "bg-[#e4eefc] text-[#37609e]", "bg-[#eceaf3] text-[#69637b]"][i % 3]}`}><Icon name="folder" size={14}/></span><span className="min-w-0 flex-1 truncate">{p.name}</span>{project?.id === p.id && <Icon name="chevron" size={14}/>}</button>)}</nav>
      </div>
      <div className="border-t border-line px-3 py-3"><div className="flex items-center gap-2 px-3 py-2 text-sm font-medium text-muted"><span className={`size-2 rounded-full ${offline ? "bg-[#af5622]" : "bg-[#26986b]"}`}/>{offline ? "Network offline" : "Connected"}</div><button onClick={() => go({ view: "account" })} aria-current={route.view === "account" ? "page" : undefined} className="mt-2 flex min-h-13 w-full items-center gap-2.5 rounded-lg border border-line bg-white px-2.5 text-left hover:bg-[#f5f2ff]"><span className="grid size-8 shrink-0 place-items-center rounded-lg bg-[#ebe3ff] text-sm font-bold text-[#593ec5]">{(model.admin || "A").slice(0, 1).toUpperCase()}</span><span className="min-w-0 flex-1 text-sm leading-tight"><strong className="block">Administrator</strong><span className="text-xs text-muted">Self-hosted console</span></span><Icon name="settings" size={16} className="text-muted"/></button></div>
    </aside>

    <div className="min-w-0">
      <header className="flex min-h-[69px] flex-wrap items-center justify-between gap-x-4 border-b border-line bg-white px-4 sm:px-8">
        <div className="flex min-w-0 flex-wrap items-center gap-1 text-sm font-medium text-muted sm:gap-2">
          <Button variant="quiet" icon="menu" aria-label="Open navigation" className="px-0! lg:hidden" onClick={() => setMobile(true)}/>
          <span className="hidden items-center gap-2 sm:flex"><Icon name="grid" size={15}/> Workspace <Icon name="chevron" size={13}/></span>
          <button className="min-h-11 max-w-[11rem] truncate px-1 font-semibold text-ink hover:text-accent" onClick={() => go({})}>{route.view === "account" ? "Account" : route.view === "nodes" ? "Nodes" : project?.name || "Workspace"}</button>
          {route.view !== "account" && route.view !== "nodes" && project && <><Icon name="chevron" size={13}/><button className="min-h-11 max-w-[9rem] truncate px-1 hover:text-accent" onClick={() => go({})}>{displayEnv}</button>{service && <><Icon name="chevron" size={13}/><button className="min-h-11 max-w-[8rem] truncate px-1 hover:text-accent" onClick={() => openService(service)}>{service.name}</button></>}</>}
        </div>
        <span className="hidden items-center gap-2 rounded-md border border-line bg-canvas px-2.5 py-1.5 text-xs font-semibold text-muted sm:flex"><Icon name="shield" size={14}/> Self-hosted</span>
      </header>
      <main className="mx-auto max-w-[1440px] px-4 pt-7 pb-12 sm:px-8 xl:px-9">
        {offline && <div role="alert" className="mb-4 rounded-lg border border-[#eedbb8] bg-[#fff3dc] p-3 text-sm text-[#744500]">Network offline. Showing the last available data. Reconnect before submitting changes.</div>}
        {loadError && <div role="alert" className="mb-4 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[#efcbd3] bg-[#fff1f4] px-4 py-3 text-sm text-[#892d45]"><span>{loadError}</span><Button onClick={() => void refreshCurrent()}>Retry</Button></div>}
        {notice && <div role="status" className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-[#ddd3fa] bg-[#f1ebff] px-4 text-sm text-[#453592]">{notice}<Button variant="quiet" icon="x" aria-label="Dismiss message" onClick={() => setNotice("")}/></div>}
        {mainContent()}
      </main>
    </div>
    {action && <ActionDialog key={`${action.kind}-${action.item ?? ""}`} action={action} service={service} model={model} project={project?.id ?? ""} env={env?.id ?? ""} offline={offline} close={() => setAction(undefined)} submit={submit}/>}
  </div>;
}
