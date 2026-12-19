export type ServiceTab =
  | "overview"
  | "releases"
  | "operations"
  | "logs"
  | "metrics"
  | "env"
  | "domains"
  | "attachments"
  | "backups"
  | "settings";

export const SERVICE_TABS: ServiceTab[] = [
  "overview",
  "releases",
  "operations",
  "logs",
  "metrics",
  "env",
  "domains",
  "attachments",
  "backups",
  "settings",
];

export interface RouteState {
  project?: string;
  env?: string;
  service?: string;
  view: string;
  item?: string;
}

export function parseRoute(hash: string): RouteState {
  const value = hash.startsWith("#") ? hash.slice(1) : hash;
  const params = new URLSearchParams(value);
  return {
    project: params.get("project") || undefined,
    env: params.get("env") || undefined,
    service: params.get("service") || undefined,
    view: params.get("view") || "services",
    item: params.get("item") || undefined,
  };
}

export function routeHref(route: Partial<RouteState>): string {
  const params = new URLSearchParams();
  if (route.project) params.set("project", route.project);
  if (route.env) params.set("env", route.env);
  if (route.service) params.set("service", route.service);
  if (route.view && route.view !== "services") params.set("view", route.view);
  if (route.item) params.set("item", route.item);
  const qs = params.toString();
  return qs ? `#${qs}` : "#";
}

export function routeHash(route: RouteState): string {
  const params = new URLSearchParams({
    project: route.project ?? "",
    env: route.env ?? "",
    service: route.service ?? "",
    view: route.view || "services",
    item: route.item ?? "",
  });
  return `#${params.toString()}`;
}
