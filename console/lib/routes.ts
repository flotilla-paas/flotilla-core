export type ServiceTab = "overview" | "releases" | "logs" | "metrics" | "env" | "domains" | "attachments" | "settings";

export const SERVICE_TABS: ServiceTab[] = [
  "overview",
  "releases",
  "logs",
  "metrics",
  "env",
  "domains",
  "attachments",
  "settings",
];

export interface RouteState {
  project?: string;
  environment?: string;
  service?: string;
  operation?: string;
  tab: ServiceTab;
}

export function parseRoute(search: string): RouteState {
  const params = new URLSearchParams(search.startsWith("?") ? search.slice(1) : search);
  const rawTab = params.get("tab") ?? "overview";
  const tab = (SERVICE_TABS as string[]).includes(rawTab) ? (rawTab as ServiceTab) : "overview";
  return {
    project: params.get("project") || undefined,
    environment: params.get("environment") || undefined,
    service: params.get("service") || undefined,
    operation: params.get("operation") || undefined,
    tab,
  };
}

export function routeHref(route: Partial<RouteState>): string {
  const params = new URLSearchParams();
  if (route.project) params.set("project", route.project);
  if (route.environment) params.set("environment", route.environment);
  if (route.service) params.set("service", route.service);
  if (route.operation) params.set("operation", route.operation);
  if (route.tab && route.tab !== "overview") params.set("tab", route.tab);
  const qs = params.toString();
  return qs ? `/?${qs}` : "/";
}

export function servicePath(project: string, environment: string, service: string, tab: ServiceTab = "overview", operation?: string): string {
  return routeHref({ project, environment, service, tab, operation });
}
