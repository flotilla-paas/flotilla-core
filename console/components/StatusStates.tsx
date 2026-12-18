"use client";

export function LoadingState({ label = "Loading…" }: { label?: string }) {
  return <div role="status" className="rounded-lg border border-line bg-panel p-4 text-sm text-slate-400">{label}</div>;
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div role="alert" className="rounded-lg border border-red-900 bg-red-950/50 p-4 text-sm text-red-200">
      <p>{message}</p>
      {onRetry && (
        <button type="button" onClick={onRetry} className="mt-2 rounded border border-red-700 px-2 py-1 text-xs hover:bg-red-900/50">
          Retry
        </button>
      )}
    </div>
  );
}

export function EmptyState({ title, body, action }: { title: string; body: string; action?: React.ReactNode }) {
  return (
    <div className="rounded-lg border border-dashed border-line bg-panel/60 p-6 text-center">
      <h2 className="text-sm font-semibold text-slate-200">{title}</h2>
      <p className="mt-1 text-sm text-slate-400">{body}</p>
      {action && <div className="mt-3">{action}</div>}
    </div>
  );
}

export function OfflineState({ onRetry }: { onRetry?: () => void }) {
  return <ErrorState message="Offline: the control plane is unreachable. Changes are not being sent." onRetry={onRetry} />;
}
