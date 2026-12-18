"use client";

import { useEffect, useState } from "react";
import type { Operation, OperationEvent } from "@/lib/types";
import { ApiClient, errorText } from "@/lib/api";

export function operationLabel(op: Operation): string {
  const labels: Record<string, string> = {
    pending: "Queued",
    running: "In progress",
    succeeded: "Succeeded",
    failed: "Failed",
    cancelled: "Cancelled",
  };
  return labels[op.status] ?? op.status;
}

export function OperationPanel({
  operation,
  events = [],
  onCancel,
  onRetry,
}: {
  operation: Operation;
  events?: OperationEvent[];
  onCancel?: () => void;
  onRetry?: () => void;
}) {
  const active = operation.status === "pending" || operation.status === "running";
  return (
    <section aria-label="Operation progress" className="rounded-xl border border-line bg-panel p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-sm font-semibold text-slate-200">Operation {operation.id}</h2>
          <p className="text-xs text-slate-400">
            {operation.kind} · {operationLabel(operation)} · stage {operation.stage || "queued"}
          </p>
        </div>
        <span className={`rounded px-2 py-1 text-xs font-medium ${operation.status === "failed" ? "bg-red-950 text-red-200" : operation.status === "succeeded" ? "bg-emerald-950 text-emerald-200" : "bg-slate-800 text-slate-200"}`}>
          {operationLabel(operation)}
        </span>
      </div>
      {operation.status === "failed" && (
        <p role="alert" className="mt-2 text-sm text-red-200">
          {operation.message || operation.failure_reason || operation.error_code || "Operation failed"}
        </p>
      )}
      {operation.rollback_of && <p className="mt-2 text-xs text-slate-400">Rollback of {operation.rollback_of}</p>}
      <div className="mt-3 flex gap-2">
        {active && onCancel && (
          <button type="button" onClick={onCancel} className="rounded border border-line px-3 py-1 text-xs hover:bg-slate-800">
            Cancel operation
          </button>
        )}
        {operation.status === "failed" && onRetry && (
          <button type="button" onClick={onRetry} className="rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950">
            Retry operation
          </button>
        )}
      </div>
      {events.length > 0 && (
        <ol aria-label="Operation events" className="mt-3 max-h-56 space-y-1 overflow-auto border-t border-line pt-2 text-xs text-slate-300">
          {events.map((event) => (
            <li key={event.id} className="flex justify-between gap-2">
              <span>{event.kind} · {event.stage}</span>
              <span className="text-slate-500">{event.message || event.status || ""}</span>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

export function OperationTracker({
  client,
  operationId,
  onOperation,
}: {
  client: ApiClient;
  operationId: string;
  onOperation?: (op: Operation) => void;
}) {
  const [operation, setOperation] = useState<Operation | null>(null);
  const [events, setEvents] = useState<OperationEvent[]>([]);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function load() {
      try {
        const op = await client.get<Operation>(`/operations/${encodeURIComponent(operationId)}`);
        if (cancelled) return;
        setOperation(op);
        onOperation?.(op);
        const list = await client.get<{ events?: OperationEvent[] }>(`/operations/${encodeURIComponent(operationId)}/events`);
        if (cancelled) return;
        if (Array.isArray(list.events)) setEvents(list.events);
        if (op.status === "pending" || op.status === "running") {
          timer = setTimeout(load, 1500);
        }
      } catch (err) {
        if (!cancelled) setError(errorText(err));
      }
    }
    void load();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
  }, [client, operationId, onOperation]);

  if (error) return <p role="alert" className="text-sm text-red-300">{error}</p>;
  if (!operation) return <p role="status" className="text-sm text-slate-400">Loading operation…</p>;
  return (
    <OperationPanel
      operation={operation}
      events={events}
      onCancel={() => {
        void client.post<Operation>(`/operations/${operation.id}/cancel`).then(setOperation).catch((err) => setError(errorText(err)));
      }}
      onRetry={() => {
        void client.post<Operation>(`/operations/${operation.id}/retry`).then((op) => setOperation(op)).catch((err) => setError(errorText(err)));
      }}
    />
  );
}
