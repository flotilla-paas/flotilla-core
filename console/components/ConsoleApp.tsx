"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { ApiClient, apiBaseFromEnv, errorText } from "@/lib/api";
import { parseRoute, routeHref, type RouteState, type ServiceTab } from "@/lib/routes";
import type { Environment, Operation, Project, Service } from "@/lib/types";
import { ServiceCreateForm, type ServiceFormValues } from "@/components/ServiceCreateForm";
import { OperationPanel } from "@/components/OperationPanel";
import { ServiceTabs } from "@/components/ServiceTabs";
import { EmptyState, ErrorState, LoadingState, OfflineState } from "@/components/StatusStates";

function serviceState(service: Service, operation?: Operation): { label: string; tone: string } {
  if (operation?.status === "failed") return { label: "Failed", tone: "bg-red-950 text-red-200" };
  if (operation?.kind === "destroy" && (operation.status === "pending" || operation.status === "running")) return { label: "Destroying", tone: "bg-amber-950 text-amber-200" };
  if (operation?.kind === "rollback" && (operation.status === "pending" || operation.status === "running")) return { label: "Rolling back", tone: "bg-amber-950 text-amber-200" };
  if (operation?.kind === "restart" && (operation.status === "pending" || operation.status === "running")) return { label: "Restarting", tone: "bg-amber-950 text-amber-200" };
  if (!service.active_release_id || service.desired_release_id !== service.active_release_id || (operation && (operation.status === "pending" || operation.status === "running"))) {
    return { label: "Deploying", tone: "bg-sky-950 text-sky-200" };
  }
  return { label: "Live", tone: "bg-emerald-950 text-emerald-200" };
}

export function ConsoleApp() {
  const searchParams = useSearchParams();
  const initialRoute = useMemo(() => parseRoute(searchParams.toString()), [searchParams]);
  const [route, setRoute] = useState<RouteState>(initialRoute);
  const [projects, setProjects] = useState<Project[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [services, setServices] = useState<Service[]>([]);
  const [operations, setOperations] = useState<Record<string, Operation>>({});
  const [loading, setLoading] = useState(true);
  const [offline, setOffline] = useState(false);
  const [error, setError] = useState("");
  const [adminName, setAdminName] = useState("");
  const [showCreateService, setShowCreateService] = useState(false);
  const [createError, setCreateError] = useState("");
  const [creating, setCreating] = useState(false);
  const [newProjectName, setNewProjectName] = useState("");
  const [newEnvironmentName, setNewEnvironmentName] = useState("");
  const [actionError, setActionError] = useState("");
  const [selectedOperation, setSelectedOperation] = useState<Operation | null>(null);

  const client = useMemo(() => {
    const base = apiBaseFromEnv();
    return new ApiClient(base, {
      onUnauthorized: () => {
        if (typeof window !== "undefined") {
          const returnTo = encodeURIComponent(window.location.href);
          window.location.assign(`${base}/login?return_to=${returnTo}`);
        }
      },
    });
  }, []);

  const navigate = useCallback((next: Partial<RouteState>, replace = false) => {
    setRoute((prev) => {
      const merged: RouteState = { ...prev, ...next, tab: next.tab ?? prev.tab };
      if (typeof window !== "undefined") {
        const href = routeHref(merged);
        if (replace) window.history.replaceState(null, "", href);
        else window.history.pushState(null, "", href);
      }
      return merged;
    });
  }, []);

  const selectedProject = useMemo(() => projects.find((p) => p.slug === route.project) ?? projects[0], [projects, route.project]);
  const selectedEnvironment = useMemo(() => environments.find((e) => e.slug === route.environment) ?? environments[0], [environments, route.environment]);
  const selectedService = useMemo(() => services.find((s) => s.slug === route.service), [services, route.service]);

  const loadProjects = useCallback(async () => {
    try {
      const session = await client.getSession();
      setAdminName(session.admin?.username ?? "");
      const list = await client.list<Project>("/projects", "projects");
      setProjects(list);
      setOffline(false);
      setError("");
      return list;
    } catch (err) {
      if (err instanceof Error && err.message.includes("unreachable")) setOffline(true);
      throw err;
    }
  }, [client]);

  const loadEnvironments = useCallback(async (projectSlug: string) => {
    const list = await client.list<Environment>(`/projects/${encodeURIComponent(projectSlug)}/environments`, "environments");
    setEnvironments(list);
    return list;
  }, [client]);

  const loadServices = useCallback(async (envId: string) => {
    const list = await client.list<Service>(`/environments/${encodeURIComponent(envId)}/services`, "services");
    setServices(list);
    const latest: Record<string, Operation> = {};
    await Promise.all(list.map(async (svc) => {
      try {
        const ops = await client.list<Operation>("/operations", "operations", new URLSearchParams({ service_id: svc.id, limit: "1" }));
        if (ops[0]) latest[svc.id] = ops[0];
      } catch {
        // keep state derived from release pointers when operations fail to load
      }
    }));
    setOperations(latest);
    return list;
  }, [client]);

  const refreshAll = useCallback(async () => {
    setLoading(true);
    try {
      const projectList = await loadProjects();
      const project = projectList.find((p) => p.slug === route.project) ?? projectList[0];
      if (project) {
        const envList = await loadEnvironments(project.slug);
        const env = envList.find((e) => e.slug === route.environment) ?? envList[0];
        if (env) await loadServices(env.id);
      }
      setLoading(false);
    } catch (err) {
      setError(errorText(err));
      setLoading(false);
    }
  }, [loadEnvironments, loadProjects, loadServices, route.environment, route.project]);

  useEffect(() => {
    void refreshAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    function onPop() {
      setRoute(parseRoute(window.location.search));
    }
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  async function chooseProject(slug: string) {
    navigate({ project: slug, environment: undefined, service: undefined, operation: undefined, tab: "overview" });
    try {
      const envs = await loadEnvironments(slug);
      if (envs[0]) await loadServices(envs[0].id);
    } catch (err) {
      setError(errorText(err));
    }
  }

  async function chooseEnvironment(slug: string) {
    const env = environments.find((e) => e.slug === slug);
    navigate({ environment: slug, service: undefined, operation: undefined, tab: "overview" });
    if (env) {
      try {
        await loadServices(env.id);
      } catch (err) {
        setError(errorText(err));
      }
    }
  }

  async function createProject() {
    if (!newProjectName.trim()) return;
    try {
      const p = await client.post<Project>("/projects", { name: newProjectName.trim() });
      setNewProjectName("");
      const list = await loadProjects();
      const created = p;
      navigate({ project: created.slug, environment: undefined, service: undefined, tab: "overview" });
      const envs = await loadEnvironments(created.slug);
      if (envs[0]) await loadServices(envs[0].id);
      if (list.length === 0) setError("Project created, but list refresh is delayed.");
    } catch (err) {
      setActionError(errorText(err));
    }
  }

  async function createEnvironment() {
    if (!selectedProject || !newEnvironmentName.trim()) return;
    try {
      const env = await client.post<Environment>(`/projects/${encodeURIComponent(selectedProject.slug)}/environments`, { name: newEnvironmentName.trim() });
      setNewEnvironmentName("");
      await loadEnvironments(selectedProject.slug);
      navigate({ environment: env.slug, service: undefined, tab: "overview" });
      await loadServices(env.id);
    } catch (err) {
      setActionError(errorText(err));
    }
  }

  async function createService(values: ServiceFormValues, deploy: boolean) {
    if (!selectedEnvironment) return;
    setCreating(true);
    setCreateError("");
    try {
      const created = await client.post<Service>(`/environments/${encodeURIComponent(selectedEnvironment.id)}/services`, values);
      let operation: Operation | undefined;
      if (deploy) {
        operation = await client.post<Operation>(`/services/${encodeURIComponent(created.id)}/deploy`, {});
        setSelectedOperation(operation);
      }
      setShowCreateService(false);
      await loadServices(selectedEnvironment.id);
      navigate({ service: created.slug, tab: deploy ? "overview" : "overview", operation: operation?.id });
    } catch (err) {
      setCreateError(errorText(err));
    } finally {
      setCreating(false);
    }
  }

  if (offline) {
    return <main className="mx-auto max-w-3xl p-8"><OfflineState onRetry={() => void refreshAll()} /></main>;
  }
  if (loading && projects.length === 0) {
    return <main className="mx-auto max-w-3xl p-8"><LoadingState label="Loading Console…" /></main>;
  }
  if (error && projects.length === 0) {
    return <main className="mx-auto max-w-3xl p-8"><ErrorState message={error} onRetry={() => void refreshAll()} /></main>;
  }

  return (
    <div className="min-h-screen">
      <header className="border-b border-line bg-panel/80">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center gap-4 px-4 py-3">
          <Link href="/" className="text-lg font-semibold tracking-tight text-accent">Flotilla</Link>
          <label className="text-xs text-slate-400">
            Project
            <select aria-label="Project switcher" value={selectedProject?.slug ?? ""} onChange={(e) => void chooseProject(e.target.value)} className="ml-2 rounded border border-line bg-ink px-2 py-1 text-sm text-slate-100">
              {projects.map((p) => <option key={p.id} value={p.slug}>{p.name}</option>)}
            </select>
          </label>
          {selectedProject && (
            <label className="text-xs text-slate-400">
              Environment
              <select aria-label="Environment switcher" value={selectedEnvironment?.slug ?? ""} onChange={(e) => void chooseEnvironment(e.target.value)} className="ml-2 rounded border border-line bg-ink px-2 py-1 text-sm text-slate-100">
                {environments.map((e) => <option key={e.id} value={e.slug}>{e.name}</option>)}
              </select>
            </label>
          )}
          <div className="ml-auto text-xs text-slate-400">{adminName ? `Signed in as ${adminName}` : "Console"}</div>
        </div>
      </header>

      <main className="mx-auto max-w-7xl space-y-6 px-4 py-6">
        {error && <ErrorState message={error} onRetry={() => void refreshAll()} />}
        {actionError && <p role="alert" className="text-sm text-red-300">{actionError}</p>}
        {projects.length === 0 ? (
          <EmptyState
            title="Create your first project"
            body="A project holds environments such as production; each environment isolates its services and data."
            action={
              <div className="flex justify-center gap-2">
                <input aria-label="New project name" placeholder="Project name" value={newProjectName} onChange={(e) => setNewProjectName(e.target.value)} className="rounded border border-line bg-ink px-2 py-1 text-sm" />
                <button type="button" onClick={() => void createProject()} className="rounded bg-accent px-3 py-1 text-sm font-medium text-slate-950">Create project</button>
              </div>
            }
          />
        ) : (
          <>
            <section className="flex flex-wrap items-center gap-3">
              <h1 className="text-xl font-semibold">{selectedProject?.name} <span className="text-sm font-normal text-slate-400">/ {selectedEnvironment?.name ?? "no environment"}</span></h1>
              <div className="ml-auto flex flex-wrap gap-2">
                <input aria-label="New project name" placeholder="New project" value={newProjectName} onChange={(e) => setNewProjectName(e.target.value)} className="rounded border border-line bg-ink px-2 py-1 text-xs" />
                <button type="button" onClick={() => void createProject()} className="rounded border border-line px-2 py-1 text-xs">New project</button>
                <input aria-label="New environment name" placeholder="New environment" value={newEnvironmentName} onChange={(e) => setNewEnvironmentName(e.target.value)} className="rounded border border-line bg-ink px-2 py-1 text-xs" />
                <button type="button" onClick={() => void createEnvironment()} className="rounded border border-line px-2 py-1 text-xs">New environment</button>
                <button type="button" onClick={() => setShowCreateService((v) => !v)} className="rounded bg-accent px-3 py-1 text-xs font-medium text-slate-950">Create service</button>
              </div>
            </section>

            {showCreateService && <ServiceCreateForm onSubmit={createService} submitting={creating} error={createError} />}

            <div className="grid gap-6 lg:grid-cols-[300px_1fr]">
              <section aria-label="Services" className="space-y-2">
                <h2 className="text-sm font-semibold uppercase tracking-wide text-slate-400">Services</h2>
                {services.length === 0 ? <EmptyState title="No services" body="Create a service to deploy your first workload." /> : services.map((svc) => {
                  const state = serviceState(svc, operations[svc.id]);
                  const selected = svc.id === selectedService?.id;
                  return (
                    <button
                      key={svc.id}
                      type="button"
                      onClick={() => navigate({ service: svc.slug, tab: "overview", operation: undefined })}
                      className={`w-full rounded-lg border p-3 text-left ${selected ? "border-accent bg-panel" : "border-line bg-panel/50 hover:bg-panel"}`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-medium">{svc.name}</span>
                        <span className={`rounded px-1.5 py-0.5 text-xs ${state.tone}`}>{state.label}</span>
                      </div>
                      <p className="mt-1 truncate text-xs text-slate-400">{svc.source === "git" ? svc.repo_url : svc.image}</p>
                      <p className="mt-1 text-xs text-slate-400">Replicas: {svc.replicas} · Active: {svc.active_release_id || "none"}</p>
                    </button>
                  );
                })}
              </section>

              <section className="space-y-4">
                {selectedService ? (
                  <>
                    <div className="rounded-xl border border-line bg-panel p-4">
                      <div className="flex flex-wrap items-start justify-between gap-2">
                        <div>
                          <h2 className="text-xl font-semibold">{selectedService.name}</h2>
                          <p className="text-xs text-slate-400">{selectedService.id} · {selectedService.source}</p>
                        </div>
                        <span className={`rounded px-2 py-1 text-xs ${serviceState(selectedService, operations[selectedService.id]).tone}`}>{serviceState(selectedService, operations[selectedService.id]).label}</span>
                      </div>
                      <div className="mt-3 grid gap-2 text-xs text-slate-300 md:grid-cols-3">
                        <p>Active release: <span className="font-mono">{selectedService.active_release_id || "none"}</span></p>
                        <p>Desired release: <span className="font-mono">{selectedService.desired_release_id || "none"}</span></p>
                        <p>Healthy / desired replicas: {selectedService.active_release_id ? selectedService.replicas : 0} / {selectedService.replicas}</p>
                      </div>
                      {selectedService.desired_release_id && selectedService.desired_release_id !== selectedService.active_release_id && (
                        <p className="mt-2 rounded bg-amber-950/40 p-2 text-xs text-amber-200">Pending restart: desired release differs from the active release. Retry the failed operation from Overview if needed.</p>
                      )}
                    </div>
                    {(selectedOperation || (route.operation && operations[selectedService.id])) && (
                      <OperationPanel
                        operation={selectedOperation && selectedOperation.id === route.operation ? selectedOperation : (operations[selectedService.id] ?? selectedOperation!)}
                        onCancel={() => { const op = selectedOperation ?? operations[selectedService.id]; if (op) void client.post<Operation>(`/operations/${op.id}/cancel`).then((updated) => { setSelectedOperation(updated); void refreshAll(); }).catch((err) => setError(errorText(err))); }}
                        onRetry={() => { const op = selectedOperation ?? operations[selectedService.id]; if (op) void client.post<Operation>(`/operations/${op.id}/retry`).then((updated) => { setSelectedOperation(updated); navigate({ operation: updated.id }); void refreshAll(); }).catch((err) => setError(errorText(err))); }}
                      />
                    )}
                    <ServiceTabs
                      client={client}
                      service={selectedService}
                      tab={route.tab as ServiceTab}
                      onTab={(tab) => navigate({ tab })}
                      onOperation={(op) => { setSelectedOperation(op); navigate({ operation: op.id }); setOperations((prev) => ({ ...prev, [selectedService.id]: op })); }}
                      onChanged={() => void refreshAll()}
                    />
                  </>
                ) : (
                  <EmptyState title="Select a service" body="Choose a service from the list to inspect its releases, logs, metrics, env, domains, attachments, and settings." />
                )}
              </section>
            </div>
          </>
        )}
      </main>
    </div>
  );
}
