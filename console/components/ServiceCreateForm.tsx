"use client";

import { useState } from "react";

export interface ServiceFormValues {
  name: string;
  type: string;
  source: string;
  image: string;
  repo_url: string;
  git_ref: string;
  build_path: string;
  start_cmd: string;
  container_port: number;
  health_path: string;
  replicas: number;
  engine: string;
  data_path: string;
}

export const initialServiceValues: ServiceFormValues = {
  name: "",
  type: "web",
  source: "image",
  image: "",
  repo_url: "",
  git_ref: "main",
  build_path: "",
  start_cmd: "",
  container_port: 80,
  health_path: "/",
  replicas: 1,
  engine: "",
  data_path: "",
};

export function validateServiceForm(values: ServiceFormValues): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!values.name.trim()) errors.name = "Service name is required";
  if (values.source === "git" && !values.repo_url.trim()) errors.repo_url = "Repository URL is required";
  if (values.source === "image" && !values.image.trim()) errors.image = "Image is required";
  if (!Number.isInteger(values.container_port) || values.container_port < 1 || values.container_port > 65535) {
    errors.container_port = "Port must be between 1 and 65535";
  }
  if (!Number.isInteger(values.replicas) || values.replicas < 1) errors.replicas = "Replicas must be at least 1";
  if (!values.health_path.trim()) errors.health_path = "Health path is required";
  if (values.type === "database" && !["postgres", "mysql", "redis"].includes(values.engine)) {
    errors.engine = "Choose a database engine";
  }
  return errors;
}

export function ServiceCreateForm({
  onSubmit,
  submitting = false,
  error,
}: {
  onSubmit: (values: ServiceFormValues, deploy: boolean) => void | Promise<void>;
  submitting?: boolean;
  error?: string;
}) {
  const [values, setValues] = useState<ServiceFormValues>(initialServiceValues);
  const [errors, setErrors] = useState<Record<string, string>>({});

  function update<K extends keyof ServiceFormValues>(key: K, value: ServiceFormValues[K]) {
    setValues((prev) => ({ ...prev, [key]: value }));
  }

  function submit(deploy: boolean) {
    const nextErrors = validateServiceForm(values);
    setErrors(nextErrors);
    if (Object.keys(nextErrors).length > 0) return;
    const payload: ServiceFormValues = { ...values };
    if (payload.type === "database" && !payload.data_path.trim()) payload.data_path = "";
    void onSubmit(payload, deploy);
  }

  return (
    <form
      aria-label="Create service"
      onSubmit={(e) => {
        e.preventDefault();
        submit(true);
      }}
      className="space-y-4 rounded-xl border border-line bg-panel p-5"
    >
      <h2 className="text-lg font-semibold">Create service</h2>
      {error && <p role="alert" className="rounded border border-red-900 bg-red-950/50 p-2 text-sm text-red-200">{error}</p>}
      <div className="grid gap-4 md:grid-cols-2">
        <label className="block text-sm">
          <span className="text-slate-300">Name</span>
          <input aria-label="Name" value={values.name} onChange={(e) => update("name", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
          {errors.name && <span className="text-xs text-red-300">{errors.name}</span>}
        </label>
        <label className="block text-sm">
          <span className="text-slate-300">Type</span>
          <select aria-label="Type" value={values.type} onChange={(e) => update("type", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2">
            <option value="web">Web</option>
            <option value="worker">Worker</option>
            <option value="database">Database</option>
          </select>
        </label>
        <label className="block text-sm">
          <span className="text-slate-300">Source</span>
          <select aria-label="Source" value={values.source} onChange={(e) => update("source", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2">
            <option value="image">Container image</option>
            <option value="git">Git repository</option>
          </select>
        </label>
        {values.source === "git" ? (
          <>
            <label className="block text-sm">
              <span className="text-slate-300">Repository URL</span>
              <input aria-label="Repository URL" value={values.repo_url} onChange={(e) => update("repo_url", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
              {errors.repo_url && <span className="text-xs text-red-300">{errors.repo_url}</span>}
            </label>
            <label className="block text-sm">
              <span className="text-slate-300">Branch / ref</span>
              <input aria-label="Git ref" value={values.git_ref} onChange={(e) => update("git_ref", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
            </label>
            <label className="block text-sm">
              <span className="text-slate-300">Build path</span>
              <input aria-label="Build path" value={values.build_path} onChange={(e) => update("build_path", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
            </label>
          </>
        ) : (
          <label className="block text-sm">
            <span className="text-slate-300">Image</span>
            <input aria-label="Image" value={values.image} onChange={(e) => update("image", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
            {errors.image && <span className="text-xs text-red-300">{errors.image}</span>}
          </label>
        )}
        <label className="block text-sm">
          <span className="text-slate-300">Container port</span>
          <input aria-label="Container port" type="number" value={values.container_port} onChange={(e) => update("container_port", Number(e.target.value))} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
          {errors.container_port && <span className="text-xs text-red-300">{errors.container_port}</span>}
        </label>
        <label className="block text-sm">
          <span className="text-slate-300">Health path</span>
          <input aria-label="Health path" value={values.health_path} onChange={(e) => update("health_path", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
          {errors.health_path && <span className="text-xs text-red-300">{errors.health_path}</span>}
        </label>
        <label className="block text-sm">
          <span className="text-slate-300">Replicas</span>
          <input aria-label="Replicas" type="number" value={values.replicas} onChange={(e) => update("replicas", Number(e.target.value))} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
          {errors.replicas && <span className="text-xs text-red-300">{errors.replicas}</span>}
        </label>
        {values.type === "database" && (
          <>
            <label className="block text-sm">
              <span className="text-slate-300">Engine</span>
              <select aria-label="Engine" value={values.engine} onChange={(e) => update("engine", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2">
                <option value="">Select engine</option>
                <option value="postgres">PostgreSQL</option>
                <option value="mysql">MySQL</option>
                <option value="redis">Redis</option>
              </select>
              {errors.engine && <span className="text-xs text-red-300">{errors.engine}</span>}
            </label>
            <label className="block text-sm">
              <span className="text-slate-300">Data path (advanced)</span>
              <input aria-label="Data path" value={values.data_path} onChange={(e) => update("data_path", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
            </label>
          </>
        )}
        <label className="block text-sm md:col-span-2">
          <span className="text-slate-300">Start command (advanced)</span>
          <input aria-label="Start command" value={values.start_cmd} onChange={(e) => update("start_cmd", e.target.value)} className="mt-1 w-full rounded border border-line bg-ink px-3 py-2" />
        </label>
      </div>
      <div className="flex flex-wrap gap-2">
        <button type="submit" disabled={submitting} className="rounded bg-accent px-4 py-2 text-sm font-medium text-slate-950 disabled:opacity-50">
          Create &amp; deploy
        </button>
        <button type="button" disabled={submitting} onClick={() => submit(false)} className="rounded border border-line px-4 py-2 text-sm hover:bg-slate-800 disabled:opacity-50">
          Create only
        </button>
      </div>
    </form>
  );
}
