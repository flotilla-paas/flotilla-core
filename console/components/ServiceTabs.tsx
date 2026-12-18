"use client";

import { useCallback, useEffect, useState } from "react";
import type { ApiClient } from "@/lib/api";
import { errorText } from "@/lib/api";
import type {
  Attachment,
  Backup,
  Domain,
  EnvVar,
  MetricPoint,
  Operation,
  Release,
  Service,
  WebhookInfo,
} from "@/lib/types";
import { SERVICE_TABS, type ServiceTab } from "@/lib/routes";
import { MAX_LOG_LINES, filterLogLines, parseLogQuery } from "@/lib/logs";
import { METRIC_RANGES, downsampleSeries, formatBytes, isMetricRange, type MetricRange } from "@/lib/metrics";
import { OperationPanel } from "@/components/OperationPanel";
import { EmptyState, ErrorState, LoadingState } from "@/components/StatusStates";

function useAsync<T>(load: () => Promise<T>, deps: unknown[]) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const reload = useCallback(() => {
    let active = true;
    setLoading(true);
    setError("");
    load()
      .then((result) => {
        if (active) setData(result);
      })
      .catch((err) => {
        if (active) setError(errorText(err));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
    // eslint-disable-next-line react-hooks/use-memo
  }, deps);
  useEffect(() => reload(), [reload]);
  return { data, error, loading, reload };
}

export function ReleasesTab({ client, service, onOperation, onChanged }: { client: ApiClient; service: Service; onOperation: (op: Operation) => void; onChanged: () => void }) {
  const { data, error, loading, reload } = useAsync(() => client.list<Release>(`/services/${encodeURIComponent(service.id)}/releases`, "releases"), [client, service.id]);
  const [target, setTarget] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [actionError, setActionError] = useState("");
  if (loading && !data) return <LoadingState label="Loading releases…" />;
  if (error) return <ErrorState message={error} onRetry={reload} />;
  const releases = data ?? [];
  const selected = releases.find((r) => r.id === target);
  return (
    <div className="space-y-4">
      <h2 className="text-base font-semibold">Releases</h2>
      {releases.length === 0 ? (
        <EmptyState title="No releases yet" body="Deploy the service to create its first release." />
      ) : (
        <table className="w-full text-left text-sm">
          <thead className="text-xs uppercase text-slate-400">
            <tr><th className="py-2">Release</th><th>Status</th><th>Source</th><th>Created</th><th>Actions</th></tr>
          </thead>
          <tbody>
            {releases.map((r) => (
              <tr key={r.id} className="border-t border-line">
                <td className="py-2">
                  {r.id} {r.id === service.active_release_id && <span className="ml-1 rounded bg-emerald-950 px-1 text-xs text-emerald-200">active</span>}
                  {r.id === service.desired_release_id && r.id !== service.active_release_id && <span className="ml-1 rounded bg-amber-950 px-1 text-xs text-amber-200">desired</span>}
                  {r.rollback_of && <div className="text-xs text-slate-400">rollback of {r.rollback_of}</div>}
                </td>
                <td>{r.status}</td>
                <td>{r.source || r.image || "-"}</td>
                <td>{r.created_at}</td>
                <td>
                  <button type="button" onClick={() => { setTarget(r.id); setConfirming(true); }} className="rounded border border-line px-2 py-1 text-xs hover:bg-slate-800">
                    Roll back to this release
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {confirming && selected && (
        <div role="dialog" aria-label="Confirm rollback" className="rounded-lg border border-amber-800 bg-amber-950/30 p-4 text-sm">
          <p>Roll back <strong>{service.name}</strong> to <strong>{selected.id}</strong>?</p>
          <p className="mt-1 text-xs text-slate-300">Current active release: {service.active_release_id || "none"}. This restores the exact runtime snapshot and creates a new release; domains stay unchanged.</p>
          {actionError && <p role="alert" className="text-red-300">{actionError}</p>}
          <div className="mt-3 flex gap-2">
            <button
              type="button"
              onClick={() => {
                setActionError("");
                void client.post<Operation>(`/services/${encodeURIComponent(service.id)}/rollback`, { release_id: selected.id })
                  .then((op) => { onOperation(op); setConfirming(false); onChanged(); reload(); })
                  .catch((err) => setActionError(errorText(err)));
              }}
              className="rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950"
            >
              Confirm rollback
            </button>
            <button type="button" onClick={() => setConfirming(false)} className="rounded border border-line px-3 py-1 text-xs">Cancel</button>
          </div>
        </div>
      )}
    </div>
  );
}

export function LogsTab({ client, service }: { client: ApiClient; service: Service }) {
  const [tail, setTail] = useState(200);
  const [since, setSince] = useState("");
  const [filter, setFilter] = useState("");
  const [follow, setFollow] = useState(false);
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  async function loadLogs() {
    setLoading(true);
    setError("");
    try {
      const query = parseLogQuery(new URLSearchParams({ tail: String(tail), since, filter, follow: "false" }).toString());
      const params = new URLSearchParams({ follow: "false", tail: String(query.tail) });
      if (query.since) params.set("since", query.since);
      if (query.filter) params.set("filter", query.filter);
      const text = await client.getText(`/services/${encodeURIComponent(service.id)}/logs`, params);
      const lines = text.split("\n").map((line) => line.replace(/^data:\s?/, "")).filter(Boolean);
      setOutput(filterLogLines(lines, query.filter, Math.min(query.tail, MAX_LOG_LINES)).join("\n"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setLoading(false);
    }
  }
  useEffect(() => {
    void loadLogs();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [service.id]);
  return (
    <div className="space-y-3">
      <h2 className="text-base font-semibold">Logs</h2>
      <div className="flex flex-wrap items-end gap-3 text-sm">
        <label>Tail <input aria-label="Tail lines" type="number" min={1} max={1000} value={tail} onChange={(e) => setTail(Number(e.target.value))} className="ml-1 w-24 rounded border border-line bg-ink px-2 py-1" /></label>
        <label>Since <input aria-label="Since" value={since} onChange={(e) => setSince(e.target.value)} placeholder="5m or RFC3339" className="ml-1 rounded border border-line bg-ink px-2 py-1" /></label>
        <label>Filter <input aria-label="Log filter" value={filter} onChange={(e) => setFilter(e.target.value)} className="ml-1 rounded border border-line bg-ink px-2 py-1" /></label>
        <label className="flex items-center gap-1"><input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} /> Follow (live)</label>
        <button type="button" onClick={() => void loadLogs()} className="rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950">Load logs</button>
      </div>
      <p className="text-xs text-slate-400">Showing at most {MAX_LOG_LINES} lines; newest lines last.</p>
      {error && <ErrorState message={error} onRetry={() => void loadLogs()} />}
      {loading ? <LoadingState label="Loading logs…" /> : output ? <pre aria-label="Service logs" className="max-h-96 overflow-auto rounded border border-line bg-black p-3 text-xs">{output}</pre> : <EmptyState title="No log lines" body="No logs matched the query." />}
    </div>
  );
}

export function MetricsTab({ client, service }: { client: ApiClient; service: Service }) {
  const [range, setRange] = useState<MetricRange>("5m");
  const { data, error, loading, reload } = useAsync(
    () => client.get<{ samples?: MetricPoint[] } | MetricPoint[]>(`/services/${encodeURIComponent(service.id)}/metrics`, new URLSearchParams({ range })),
    [client, service.id, range],
  );
  const samples: MetricPoint[] = Array.isArray(data) ? data : data?.samples ?? [];
  const cpu = downsampleSeries(samples.map((s) => s.cpu_percent));
  const mem = downsampleSeries(samples.map((s) => s.mem_used_bytes));
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h2 className="text-base font-semibold">Metrics</h2>
        <div role="group" aria-label="Metric range" className="flex gap-1">
          {METRIC_RANGES.map((r) => (
            <button key={r} type="button" aria-pressed={range === r} onClick={() => setRange(r)} className={`rounded px-2 py-1 text-xs ${range === r ? "bg-accent text-slate-950" : "border border-line"}`}>{r}</button>
          ))}
        </div>
      </div>
      {loading && !data && <LoadingState label="Loading metrics…" />}
      {error && <ErrorState message={error} onRetry={reload} />}
      {!loading && !error && samples.length === 0 && <EmptyState title="No metrics yet" body="Samples appear after the service runs for a few seconds." />}
      {samples.length > 0 && (
        <div className="grid gap-3 md:grid-cols-2">
          <ChartCard label={`CPU % (${range})`} values={cpu} format={(v) => `${v.toFixed(1)}%`} />
          <ChartCard label={`Memory (${range})`} values={mem} format={(v) => formatBytes(v)} />
          <div className="rounded border border-line bg-panel p-3 text-sm">
            <p>Network RX/TX: {formatBytes(samples[samples.length - 1]?.network_rx_bytes ?? 0)} / {formatBytes(samples[samples.length - 1]?.network_tx_bytes ?? 0)}</p>
            <p>Restarts: {samples[samples.length - 1]?.restart_count ?? 0}</p>
          </div>
        </div>
      )}
    </div>
  );
}

function ChartCard({ label, values, format }: { label: string; values: number[]; format: (value: number) => string }) {
  const max = Math.max(1, ...values);
  return (
    <figure className="rounded border border-line bg-panel p-3">
      <figcaption className="text-xs text-slate-300">{label}</figcaption>
      <div role="img" aria-label={label} className="mt-2 flex h-24 items-end gap-0.5">
        {values.map((v, i) => <div key={i} className="flex-1 bg-accent/70" style={{ height: `${Math.max(2, (v / max) * 100)}%` }} />)}
      </div>
      <p className="mt-1 text-xs text-slate-400">Latest: {values.length ? format(values[values.length - 1]) : "-"}</p>
    </figure>
  );
}

export function EnvTab({ client, service, onOperation }: { client: ApiClient; service: Service; onOperation: (op: Operation) => void }) {
  const { data, error, loading, reload } = useAsync(() => client.get<{ env?: EnvVar[] }>(`/services/${encodeURIComponent(service.id)}/env`), [client, service.id]);
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [secret, setSecret] = useState(true);
  const [importText, setImportText] = useState("");
  const [message, setMessage] = useState("");
  const [actionError, setActionError] = useState("");
  async function save() {
    setActionError("");
    setMessage("");
    try {
      const result = await client.put<{ operation_id?: string }>(`/services/${encodeURIComponent(service.id)}/env`, { key, value, secret, restart: true });
      setValue("");
      setMessage(`Saved ${key}. Values are write-only and are never shown again.`);
      if (result.operation_id) onOperation({ id: result.operation_id, service_id: service.id, kind: "restart", status: "pending", stage: "queued", created_at: new Date().toISOString(), updated_at: new Date().toISOString() });
      reload();
    } catch (err) {
      setActionError(errorText(err));
    }
  }
  if (loading && !data) return <LoadingState label="Loading env…" />;
  if (error) return <ErrorState message={error} onRetry={reload} />;
  const vars = data?.env ?? [];
  return (
    <div className="space-y-4">
      <h2 className="text-base font-semibold">Environment variables</h2>
      <p className="text-xs text-slate-400">Values are write-only: the API returns keys and metadata only and never reveals saved values. Changing config creates a new release and restart operation.</p>
      {vars.length === 0 ? <EmptyState title="No env vars" body="Add a key below or import a .env file." /> : (
        <table className="w-full text-left text-sm">
          <thead className="text-xs uppercase text-slate-400"><tr><th className="py-2">Key</th><th>Secret</th><th>Updated</th><th /></tr></thead>
          <tbody>
            {vars.map((v) => (
              <tr key={v.key} className="border-t border-line">
                <td className="py-2 font-mono">{v.key}</td>
                <td>{v.secret ? "yes" : "no"}</td>
                <td>{v.updated_at}</td>
                <td>
                  <button type="button" onClick={() => { if (window.confirm(`Delete ${v.key}?`)) void client.delete(`/services/${encodeURIComponent(service.id)}/env/${encodeURIComponent(v.key)}`).then(reload).catch((err) => setActionError(errorText(err))); }} className="text-xs text-red-300 underline">Delete</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="rounded border border-line bg-panel p-4">
        <h3 className="text-sm font-semibold">Set variable</h3>
        <div className="mt-2 grid gap-2 md:grid-cols-3">
          <input aria-label="Env key" placeholder="KEY" value={key} onChange={(e) => setKey(e.target.value)} className="rounded border border-line bg-ink px-2 py-1" />
          <input aria-label="Env value" type="password" autoComplete="off" placeholder="Value (write-only)" value={value} onChange={(e) => setValue(e.target.value)} className="rounded border border-line bg-ink px-2 py-1" />
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={secret} onChange={(e) => setSecret(e.target.checked)} /> Secret</label>
        </div>
        <button type="button" onClick={() => void save()} disabled={!key} className="mt-2 rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950 disabled:opacity-50">Save variable</button>
        {message && <p role="status" className="mt-2 text-xs text-emerald-300">{message}</p>}
        {actionError && <p role="alert" className="mt-2 text-xs text-red-300">{actionError}</p>}
      </div>
      <div className="rounded border border-line bg-panel p-4">
        <h3 className="text-sm font-semibold">Import .env</h3>
        <textarea aria-label="Import env" value={importText} onChange={(e) => setImportText(e.target.value)} rows={4} className="mt-2 w-full rounded border border-line bg-ink p-2 font-mono text-xs" />
        <button type="button" disabled={!importText.trim()} onClick={() => { setActionError(""); void client.post(`/services/${encodeURIComponent(service.id)}/env/import`, { dotenv: importText, secret, restart: true }).then(() => { setImportText(""); setMessage("Imported env file."); reload(); }).catch((err) => setActionError(errorText(err))); }} className="mt-2 rounded border border-line px-3 py-1 text-xs disabled:opacity-50">Import</button>
      </div>
    </div>
  );
}

export function DomainsTab({ client, service }: { client: ApiClient; service: Service }) {
  const { data, error, loading, reload } = useAsync(() => client.list<Domain>(`/services/${encodeURIComponent(service.id)}/domains`, "domains"), [client, service.id]);
  const [hostname, setHostname] = useState("");
  const [actionError, setActionError] = useState("");
  if (loading && !data) return <LoadingState label="Loading domains…" />;
  if (error) return <ErrorState message={error} onRetry={reload} />;
  const domains = data ?? [];
  return (
    <div className="space-y-4">
      <h2 className="text-base font-semibold">Domains</h2>
      {domains.length === 0 ? <EmptyState title="No domains" body="A managed hostname is created on first deploy." /> : (
        <div className="space-y-2">
          {domains.map((d) => (
            <div key={d.id} className="rounded border border-line bg-panel p-3 text-sm">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <span className="font-mono">{d.hostname}</span>
                  <span className="ml-2 rounded bg-slate-800 px-1 text-xs">{d.domain_type || (d.managed ? "managed" : "custom")}</span>
                </div>
                {!d.managed && <button type="button" onClick={() => { if (window.confirm(`Remove ${d.hostname}?`)) void client.delete(`/services/${encodeURIComponent(service.id)}/domains/${encodeURIComponent(d.id)}`).then(reload).catch((err) => setActionError(errorText(err))); }} className="text-xs text-red-300 underline">Remove</button>}
              </div>
              <p className="mt-1 text-xs text-slate-400">Status: {d.status || "-"} · Certificate: {d.certificate_status || "pending"}{d.certificate_expires_at ? ` · expires ${d.certificate_expires_at}` : ""}</p>
              {d.dns_instructions && <p className="mt-1 text-xs text-slate-300">DNS: {d.dns_instructions}</p>}
              {d.certificate_error && <p className="text-xs text-red-300">{d.certificate_error}</p>}
            </div>
          ))}
        </div>
      )}
      <div className="flex gap-2">
        <input aria-label="Custom hostname" placeholder="app.example.com" value={hostname} onChange={(e) => setHostname(e.target.value)} className="rounded border border-line bg-ink px-2 py-1" />
        <button type="button" onClick={() => { setActionError(""); void client.post(`/services/${encodeURIComponent(service.id)}/domains`, { hostname }).then(() => { setHostname(""); reload(); }).catch((err) => setActionError(errorText(err))); }} className="rounded border border-line px-3 py-1 text-xs">Add custom domain</button>
      </div>
      {actionError && <p role="alert" className="text-xs text-red-300">{actionError}</p>}
    </div>
  );
}

export function AttachmentsTab({ client, service }: { client: ApiClient; service: Service }) {
  const { data, error, loading, reload } = useAsync(() => client.list<Attachment>(`/services/${encodeURIComponent(service.id)}/attachments`, "attachments"), [client, service.id]);
  const [provider, setProvider] = useState("");
  const [envKey, setEnvKey] = useState("DATABASE_URL");
  const [actionError, setActionError] = useState("");
  if (loading && !data) return <LoadingState label="Loading attachments…" />;
  if (error) return <ErrorState message={error} onRetry={reload} />;
  const attachments = data ?? [];
  return (
    <div className="space-y-4">
      <h2 className="text-base font-semibold">Attachments</h2>
      <p className="text-xs text-slate-400">Attached service connection values are injected at runtime and never shown here.</p>
      {attachments.length === 0 ? <EmptyState title="No attachments" body="Connect this service to a database in the same environment." /> : (
        <table className="w-full text-left text-sm">
          <thead className="text-xs uppercase text-slate-400"><tr><th className="py-2">Attachment</th><th>Provider</th><th>Env key</th><th /></tr></thead>
          <tbody>
            {attachments.map((a) => (
              <tr key={a.id} className="border-t border-line">
                <td className="py-2 font-mono">{a.id}</td>
                <td className="font-mono">{a.provider_id}</td>
                <td className="font-mono">{a.env_key}</td>
                <td><button type="button" onClick={() => { if (window.confirm(`Remove attachment ${a.id}?`)) void client.delete(`/services/${encodeURIComponent(service.id)}/attach/${encodeURIComponent(a.id)}`).then(reload).catch((err) => setActionError(errorText(err))); }} className="text-xs text-red-300 underline">Remove</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="flex flex-wrap gap-2">
        <input aria-label="Provider service" placeholder="Provider service ID" value={provider} onChange={(e) => setProvider(e.target.value)} className="rounded border border-line bg-ink px-2 py-1" />
        <input aria-label="Attachment env key" value={envKey} onChange={(e) => setEnvKey(e.target.value)} className="rounded border border-line bg-ink px-2 py-1" />
        <button type="button" disabled={!provider} onClick={() => { setActionError(""); void client.post(`/services/${encodeURIComponent(service.id)}/attach`, { provider_id: provider, env_key: envKey }).then(() => { setProvider(""); reload(); }).catch((err) => setActionError(errorText(err))); }} className="rounded border border-line px-3 py-1 text-xs disabled:opacity-50">Add attachment</button>
      </div>
      {actionError && <p role="alert" className="text-xs text-red-300">{actionError}</p>}
    </div>
  );
}

export function SettingsTab({ client, service, onOperation, onChanged }: { client: ApiClient; service: Service; onOperation: (op: Operation) => void; onChanged: () => void }) {
  const backups = useAsync(() => client.list<Backup>(`/services/${encodeURIComponent(service.id)}/backups`, "backups"), [client, service.id]);
  const webhook = useAsync(() => client.get<WebhookInfo>(`/services/${encodeURIComponent(service.id)}/webhook`), [client, service.id]);
  const [replicas, setReplicas] = useState(service.replicas);
  const [rotatedSecret, setRotatedSecret] = useState("");
  const [actionError, setActionError] = useState("");
  const [confirmName, setConfirmName] = useState("");
  const [purgeData, setPurgeData] = useState(false);
  const isDatabase = service.type === "database";
  const destroyEnabled = confirmName === service.name && (!isDatabase || purgeData);
  return (
    <div className="space-y-6">
      <section className="rounded border border-line bg-panel p-4">
        <h2 className="text-base font-semibold">Scale</h2>
        <div className="mt-2 flex items-end gap-2">
          <label className="text-sm">Replicas <input aria-label="Scale replicas" type="number" min={1} value={replicas} onChange={(e) => setReplicas(Number(e.target.value))} className="ml-2 w-24 rounded border border-line bg-ink px-2 py-1" /></label>
          <button type="button" onClick={() => { setActionError(""); void client.post<Operation>(`/services/${encodeURIComponent(service.id)}/scale`, { replicas }).then(onOperation).then(onChanged).catch((err) => setActionError(errorText(err))); }} className="rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950">Scale service</button>
        </div>
      </section>
      <section className="rounded border border-line bg-panel p-4">
        <h2 className="text-base font-semibold">Webhook</h2>
        {webhook.error ? <ErrorState message={webhook.error} onRetry={webhook.reload} /> : webhook.data ? (
          <div className="mt-2 space-y-1 text-sm">
            <p>Endpoint: <span className="font-mono">{webhook.data.endpoint_url || "-"}</span></p>
            <p>Ref: <span className="font-mono">{webhook.data.ref || "-"}</span></p>
            <button type="button" onClick={() => { setActionError(""); void client.post<WebhookInfo>(`/services/${encodeURIComponent(service.id)}/webhook/rotate`, {}).then((res) => { setRotatedSecret(res.secret || ""); webhook.reload(); }).catch((err) => setActionError(errorText(err))); }} className="rounded border border-line px-3 py-1 text-xs">Rotate webhook secret</button>
            {rotatedSecret && <p role="status" className="rounded bg-amber-950/50 p-2 text-xs text-amber-200">New secret (shown once): <span className="font-mono">{rotatedSecret}</span></p>}
          </div>
        ) : <LoadingState label="Loading webhook…" />}
      </section>
      <section className="rounded border border-line bg-panel p-4">
        <h2 className="text-base font-semibold">Backups</h2>
        <div className="mt-2 flex gap-2">
          <button type="button" onClick={() => { setActionError(""); void client.post<Backup>(`/services/${encodeURIComponent(service.id)}/backups`, {}).then(() => backups.reload()).catch((err) => setActionError(errorText(err))); }} className="rounded border border-line px-3 py-1 text-xs">Create backup</button>
        </div>
        {backups.error && <ErrorState message={backups.error} onRetry={backups.reload} />}
        {backups.loading && !backups.data && <LoadingState label="Loading backups…" />}
        {backups.data && backups.data.length === 0 && <p className="mt-2 text-xs text-slate-400">No backups yet.</p>}
        {backups.data && backups.data.length > 0 && (
          <ul className="mt-2 space-y-2 text-sm">
            {backups.data.map((b) => (
              <li key={b.id} className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2">
                <span className="font-mono">{b.id} · {b.filename} · {formatBytes(b.size_bytes)}</span>
                <span className="flex gap-2 text-xs">
                  <a href={client.downloadPath(b.id)} className="underline">Download</a>
                  <button type="button" onClick={() => { if (window.confirm(`Restore ${b.id}? The service will be briefly offline.`)) void client.post<Operation>(`/backups/${encodeURIComponent(b.id)}/restore`, {}).then(onOperation).catch((err) => setActionError(errorText(err))); }} className="underline">Restore</button>
                  <button type="button" onClick={() => { if (window.confirm(`Delete backup ${b.id}?`)) void client.delete(`/backups/${encodeURIComponent(b.id)}`).then(() => backups.reload()).catch((err) => setActionError(errorText(err))); }} className="text-red-300 underline">Delete</button>
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>
      <section className="rounded border border-red-900 bg-red-950/20 p-4">
        <h2 className="text-base font-semibold text-red-200">Destroy service</h2>
        <p className="mt-1 text-xs text-slate-300">Type <span className="font-mono">{service.name}</span> to confirm. This cannot be undone.</p>
        <input aria-label="Confirm service name" value={confirmName} onChange={(e) => setConfirmName(e.target.value)} className="mt-2 rounded border border-line bg-ink px-2 py-1 text-sm" />
        {isDatabase && (
          <label className="mt-2 flex items-center gap-2 text-sm text-red-200">
            <input aria-label="Delete database data" type="checkbox" checked={purgeData} onChange={(e) => setPurgeData(e.target.checked)} />
            Delete persistent data (purge_data)
          </label>
        )}
        <button
          type="button"
          disabled={!destroyEnabled}
          onClick={() => { setActionError(""); void client.request<Operation>("DELETE", `/services/${encodeURIComponent(service.id)}`, { purge_data: purgeData }).then((op) => { onOperation(op); onChanged(); }).catch((err) => setActionError(errorText(err))); }}
          className="mt-3 rounded bg-red-700 px-3 py-1 text-xs font-medium text-white disabled:cursor-not-allowed disabled:opacity-40"
        >
          Destroy service
        </button>
      </section>
      {actionError && <p role="alert" className="text-sm text-red-300">{actionError}</p>}
    </div>
  );
}

export function ServiceTabs({
  client,
  service,
  tab,
  onTab,
  onOperation,
  onChanged,
}: {
  client: ApiClient;
  service: Service;
  tab: ServiceTab;
  onTab: (tab: ServiceTab) => void;
  onOperation: (op: Operation) => void;
  onChanged: () => void;
}) {
  return (
    <div className="space-y-4">
      <div role="tablist" aria-label="Service sections" className="flex flex-wrap gap-1 border-b border-line pb-2">
        {SERVICE_TABS.map((name) => (
          <button key={name} type="button" role="tab" aria-selected={tab === name} onClick={() => onTab(name)} className={`rounded px-3 py-1 text-sm capitalize ${tab === name ? "bg-accent text-slate-950" : "text-slate-300 hover:bg-slate-800"}`}>
            {name}
          </button>
        ))}
      </div>
      <div role="tabpanel">
        {tab === "overview" && <OverviewTab client={client} service={service} onOperation={onOperation} />}
        {tab === "releases" && <ReleasesTab client={client} service={service} onOperation={onOperation} onChanged={onChanged} />}
        {tab === "logs" && <LogsTab client={client} service={service} />}
        {tab === "metrics" && <MetricsTab client={client} service={service} />}
        {tab === "env" && <EnvTab client={client} service={service} onOperation={onOperation} />}
        {tab === "domains" && <DomainsTab client={client} service={service} />}
        {tab === "attachments" && <AttachmentsTab client={client} service={service} />}
        {tab === "settings" && <SettingsTab client={client} service={service} onOperation={onOperation} onChanged={onChanged} />}
      </div>
    </div>
  );
}

function OverviewTab({ client, service, onOperation, }: { client: ApiClient; service: Service; onOperation: (op: Operation) => void }) {
  const { data, error, loading, reload } = useAsync(() => client.list<Operation>("/operations", "operations", new URLSearchParams({ service_id: service.id })), [client, service.id]);
  if (loading && !data) return <LoadingState label="Loading operations…" />;
  if (error) return <ErrorState message={error} onRetry={reload} />;
  const operations = data ?? [];
  const latest = operations[0];
  return (
    <div className="space-y-4">
      {latest ? <OperationPanel operation={latest} onCancel={() => { void client.post<Operation>(`/operations/${latest.id}/cancel`).then(() => reload()).catch(() => reload()); }} onRetry={() => { void client.post<Operation>(`/operations/${latest.id}/retry`).then((op) => { onOperation(op); reload(); }).catch(() => reload()); }} /> : <EmptyState title="No operations yet" body="Deploy the service to see progress here." />}
      <p className="text-xs text-slate-400">Active release: {service.active_release_id || "none"} · Desired: {service.desired_release_id || "none"} · Replicas: {service.replicas}</p>
    </div>
  );
}
