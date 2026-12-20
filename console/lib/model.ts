import type {
  APIToken,
  Backup,
  Domain,
  EnvVar,
  Environment,
  Node,
  Operation,
  OperationEvent,
  Project,
  Release,
  Service,
  WebhookInfo,
} from "@/lib/types";

export interface RuntimeView {
  source: string;
  image: string;
  repo: string;
  ref: string;
  path: string;
  port: number;
  health: string;
  command: string;
  replicas: number;
  engine: string;
  dataPath: string;
}

export interface ProjectView {
  id: string;
  name: string;
  slug: string;
  environments: Environment[];
}

export interface ReleaseView {
  id: string;
  time: number;
  status: string;
  runtime: RuntimeView;
  keys: string[];
  attachments: string[];
  from?: string;
  message?: string;
}

export interface DomainView {
  id: string;
  host: string;
  managed: boolean;
  dns: string;
  cert: string;
  expires?: number;
  dnsInstructions?: string;
  dnsTarget?: string;
  certError?: string;
}

export interface BackupView {
  id: string;
  name: string;
  size: string;
  time: number;
  serviceId: string;
}

export interface VarView {
  key: string;
  secret: boolean;
  time: number;
}

export interface AttachmentView {
  id: string;
  provider: string;
  key: string;
}

export interface WebhookView {
  endpoint: string;
  ref: string;
  configured: boolean;
  rotatedAt?: number;
}

export interface ServiceView {
  id: string;
  name: string;
  slug: string;
  project: string;
  env: string;
  type: string;
  source: string;
  runtime: RuntimeView;
  active?: string;
  desired?: string;
  releases: ReleaseView[];
  vars: VarView[];
  domains: DomainView[];
  attachments: AttachmentView[];
  backups: BackupView[];
  webhook?: WebhookView;
}

export interface OperationEventView {
  id: number;
  time: number;
  stage: string;
  message: string;
}

export interface OperationView {
  id: string;
  service: string;
  name: string;
  project: string;
  env: string;
  kind: string;
  status: string;
  stage: string;
  time: number;
  events: OperationEventView[];
  target?: string;
  error?: string;
  backup?: string;
  rawKind: string;
  rawStage: string;
  rawStatus: string;
  rollbackOf?: string;
}

export interface TokenView {
  id: string;
  name: string;
  prefix: string;
  time: number;
  expires?: string;
  revoked?: boolean;
  lastUsed?: number;
}

export interface NodeView {
  id: string;
  name: string;
  status: string;
  draining: boolean;
  local: boolean;
  address: string;
  port: number;
  agent: string;
  os: string;
  arch: string;
  hint: string;
  lastSeen?: number;
}

export interface Model {
  projects: ProjectView[];
  services: ServiceView[];
  operations: OperationView[];
  tokens: TokenView[];
  archives: BackupView[];
  nodes: NodeView[];
  admin: string;
}

const stageLabels: Record<string, string> = {
  queued: "Queued",
  build: "Build",
  startup: "Startup",
  health_gate: "Health gate",
  route_swap: "Route swap",
  backend_commit: "Backend commit",
  drain: "Drain",
  cleanup: "Cleanup",
  destroy: "Destroy",
};

const statusLabels: Record<string, string> = {
  pending: "Pending",
  running: "Running",
  succeeded: "Succeeded",
  failed: "Failed",
  cancelled: "Cancelled",
  building: "Building",
  built: "Built",
  active: "Active",
  inactive: "Inactive",
  verified: "Verified",
  error: "Error",
  none: "None",
  renewing: "Renewing",
};

export function label(value: string | undefined): string {
  if (!value) return "—";
  return statusLabels[value] ?? stageLabels[value] ?? value;
}

export function utc(time: number | undefined): string {
  if (!time || !Number.isFinite(time)) return "—";
  return new Date(time).toISOString().slice(0, 16).replace("T", " ") + " UTC";
}

export function relative(time: number): string {
  const m = Math.max(0, Math.floor((Date.now() - time) / 60000));
  return m < 1 ? "Just now" : m < 60 ? `${m}m ago` : m < 1440 ? `${Math.floor(m / 60)}h ago` : `${Math.floor(m / 1440)}d ago`;
}

export function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let n = value;
  let unit = 0;
  while (n >= 1024 && unit < units.length - 1) {
    n /= 1024;
    unit += 1;
  }
  return `${n.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}

export function runtimeFromRelease(release: Release, service: Service): RuntimeView {
  return {
    source: release.source ?? service.source,
    image: release.image ?? service.image ?? "",
    repo: release.repo_url ?? service.repo_url ?? "",
    ref: release.git_ref ?? service.git_ref ?? "",
    path: release.build_path ?? service.build_path ?? "",
    port: release.container_port ?? service.container_port,
    health: release.health_path ?? service.health_path,
    command: release.start_cmd ?? service.start_cmd ?? "",
    replicas: release.replicas ?? service.replicas,
    engine: release.engine ?? service.engine ?? "",
    dataPath: release.data_path ?? service.data_path ?? "",
  };
}

export function runtimeFromService(service: Service): RuntimeView {
  return {
    source: service.source,
    image: service.image ?? "",
    repo: service.repo_url ?? "",
    ref: service.git_ref ?? "",
    path: service.build_path ?? "",
    port: service.container_port,
    health: service.health_path,
    command: service.start_cmd ?? "",
    replicas: service.replicas,
    engine: service.engine ?? "",
    dataPath: service.data_path ?? "",
  };
}

export function mapRelease(release: Release, service: Service): ReleaseView {
  return {
    id: release.id,
    time: Date.parse(release.created_at),
    status: label(release.status),
    runtime: runtimeFromRelease(release, service),
    keys: [],
    attachments: (release.attachments ?? []).map((a) => a.env_key),
    from: release.rollback_of,
    message: release.message,
  };
}

export function mapDomain(domain: Domain): DomainView {
  const expires = domain.certificate_expires_at ? Date.parse(domain.certificate_expires_at) : undefined;
  const rawCert = label(domain.certificate_status ?? "none");
  const cert = expires && expires <= Date.now() ? "Expired" : expires && expires - Date.now() < 7 * 86400000 ? "Expiring" : rawCert;
  return {
    id: domain.id,
    host: domain.hostname,
    managed: domain.managed,
    dns: label(domain.status),
    cert,
    expires,
    dnsInstructions: domain.dns_instructions,
    dnsTarget: domain.dns_verification_target,
    certError: domain.certificate_error,
  };
}

export function mapNode(node: Node): NodeView {
  return {
    id: node.id,
    name: node.name,
    status: node.status,
    draining: node.draining,
    local: node.is_local,
    address: node.address ?? "",
    port: node.proxy_port ?? 0,
    agent: node.agent_version ?? "",
    os: node.os ?? "",
    arch: node.arch ?? "",
    hint: node.connection_hint ?? "",
    lastSeen: node.last_seen_at ? Date.parse(node.last_seen_at) : undefined,
  };
}

export function mapBackup(backup: Backup): BackupView {
  return {
    id: backup.id,
    name: backup.filename,
    size: formatBytes(backup.size_bytes),
    time: Date.parse(backup.created_at),
    serviceId: backup.service_id,
  };
}

export function mapService(
  service: Service,
  details: {
    releases: Release[];
    vars: EnvVar[];
    domains: Domain[];
    attachments: { id: string; provider_id: string; env_key: string }[];
    backups: Backup[];
    webhook?: WebhookInfo | null;
  },
  baseApiUrl: string,
): ServiceView {
  const releases = details.releases.map((release) => mapRelease(release, service));
  const active = releases.find((release) => release.id === service.active_release_id);
  const runtime = active?.runtime ?? runtimeFromService(service);
  const webhook = details.webhook
    ? {
        endpoint: details.webhook.endpoint_url
          ? details.webhook.endpoint_url.startsWith("http")
            ? details.webhook.endpoint_url
            : `${baseApiUrl.replace(/\/$/, "")}${details.webhook.endpoint_url}`
          : "",
        ref: details.webhook.ref ?? service.git_ref ?? "",
        configured: Boolean(details.webhook.secret_configured),
        rotatedAt: details.webhook.rotated_at ? Date.parse(details.webhook.rotated_at) : undefined,
      }
    : undefined;
  return {
    id: service.id,
    name: service.name,
    slug: service.slug,
    project: service.project_id,
    env: service.environment_id,
    type: service.type,
    source: service.source,
    runtime: { ...runtime, replicas: active?.runtime.replicas ?? service.replicas },
    active: service.active_release_id,
    desired: service.desired_release_id,
    releases,
    vars: details.vars.map((variable) => ({ key: variable.key, secret: variable.secret, time: Date.parse(variable.updated_at) })),
    domains: details.domains.map(mapDomain),
    attachments: details.attachments.map((attachment) => ({ id: attachment.id, provider: attachment.provider_id, key: attachment.env_key })),
    backups: details.backups.map(mapBackup),
    webhook,
  };
}

export function operationKindLabel(kind: string, source?: string): string {
  switch (kind) {
    case "deploy":
      return source === "git" ? "Build & deploy" : "Deploy";
    case "build":
      return "Build & deploy";
    case "config_change":
      return "Config change";
    case "restart":
      return "Config restart";
    case "scale":
      return "Scale";
    case "rollback":
      return "Rollback";
    case "destroy":
      return "Destroy";
    case "restore":
      return "Restore";
    default:
      return label(kind);
  }
}

const rawPlans: Record<string, { stages: string[]; commit: string }> = {
  deploy: { stages: ["queued", "build", "startup", "health_gate", "route_swap", "drain", "cleanup"], commit: "route_swap" },
  build: { stages: ["queued", "build", "startup", "health_gate", "route_swap", "drain", "cleanup"], commit: "route_swap" },
  rollback: { stages: ["queued", "startup", "health_gate", "route_swap", "drain", "cleanup"], commit: "route_swap" },
  config_change: { stages: ["queued", "startup", "health_gate", "backend_commit", "drain", "cleanup"], commit: "backend_commit" },
  restart: { stages: ["queued", "startup", "health_gate", "backend_commit", "drain", "cleanup"], commit: "backend_commit" },
  scale: { stages: ["queued", "backend_commit", "cleanup"], commit: "backend_commit" },
  destroy: { stages: ["queued", "destroy", "cleanup"], commit: "destroy" },
  restore: { stages: ["queued", "startup", "cleanup"], commit: "startup" },
};

export function stages(operation: OperationView): string[] {
  const plan = rawPlans[operation.rawKind] ?? rawPlans.deploy;
  return plan.stages.map((stage) => stageLabels[stage] ?? stage);
}

export function busy(operation: Pick<OperationView, "rawStatus">): boolean {
  return operation.rawStatus === "pending" || operation.rawStatus === "running";
}

export function canCancel(operation: OperationView): boolean {
  if (!busy(operation)) return false;
  const plan = rawPlans[operation.rawKind] ?? rawPlans.deploy;
  const current = plan.stages.indexOf(operation.rawStage);
  const commit = plan.stages.indexOf(plan.commit);
  if (current < 0) return true;
  return current < commit;
}

export function mapOperation(operation: Operation, serviceById: Map<string, ServiceView>, events: OperationEventView[] = []): OperationView {
  const service = serviceById.get(operation.service_id);
  const failure = operation.failure_reason ? operation.failure_reason.replace(/_/g, " ").toUpperCase() : "";
  const message = operation.message ?? "";
  const error = operation.status === "failed" || operation.status === "cancelled"
    ? [failure, message].filter(Boolean).join(" — ") || operation.error_code || "Operation did not complete."
    : undefined;
  return {
    id: operation.id,
    service: operation.service_id,
    name: service?.name ?? operation.service_id,
    project: service?.project ?? operation.project_id ?? "",
    env: service?.env ?? operation.environment_id ?? "",
    kind: operationKindLabel(operation.kind, service?.source),
    status: label(operation.status),
    stage: label(operation.stage),
    time: Date.parse(operation.created_at),
    events,
    target: operation.target_release_id || undefined,
    error,
    backup: operation.backup_id || undefined,
    rawKind: operation.kind,
    rawStage: operation.stage,
    rawStatus: operation.status,
    rollbackOf: operation.rollback_of || undefined,
  };
}

export function mapOperationEvent(event: OperationEvent): OperationEventView {
  return {
    id: event.id,
    time: Date.parse(event.created_at),
    stage: label(event.stage),
    message: event.message || label(event.kind),
  };
}

export function mapToken(token: APIToken): TokenView {
  return {
    id: token.id,
    name: token.name,
    prefix: token.prefix,
    time: Date.parse(token.created_at),
    expires: token.expires_at ? new Date(token.expires_at).toISOString().slice(0, 10) : undefined,
    revoked: Boolean(token.revoked_at),
    lastUsed: token.last_used_at ? Date.parse(token.last_used_at) : undefined,
  };
}

export const validSlug = (value: string) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(value);
export const validKey = (value: string) => /^[A-Za-z_][A-Za-z_0-9]*$/.test(value);

export function active(service: ServiceView): ReleaseView | undefined {
  return service.releases.find((release) => release.id === service.active);
}

export function desired(service: ServiceView): ReleaseView | undefined {
  return service.releases.find((release) => release.id === service.desired);
}

export function emptyModel(): Model {
  return { projects: [], services: [], operations: [], tokens: [], archives: [], nodes: [], admin: "" };
}

export function projectEnvironments(project: ProjectView | undefined): Environment[] {
  return project?.environments ?? [];
}

export function projectName(projects: ProjectView[], id: string): string {
  return projects.find((project) => project.id === id)?.name ?? id;
}

export function envLabel(env: Environment | undefined): string {
  return env?.name ?? env?.slug ?? "";
}

export function asProjectView(project: Project, environments: Environment[]): ProjectView {
  return { id: project.id, name: project.name, slug: project.slug, environments };
}
