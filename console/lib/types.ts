export type ProjectID = string;
export type EnvironmentID = string;
export type ServiceID = string;
export type OperationID = string;
export type ReleaseID = string;
export type DomainID = string;
export type AttachmentID = string;
export type BackupID = string;
export type TokenID = string;
export type NodeID = string;

export type OperationStatus = "pending" | "running" | "succeeded" | "failed" | "cancelled";
export type ServiceType = "web" | "database";
export type SourceType = "image" | "git";
export type ReleaseStatus = "pending" | "building" | "built" | "active" | "inactive" | "failed";
export type DomainStatus = "pending" | "verified" | "active" | "error";
export type CertificateStatus = "none" | "pending" | "renewing" | "active" | "error";
export type NodeStatus = "pending" | "online" | "offline";

export interface Admin {
  id: string;
  username: string;
  created_at?: string;
  updated_at?: string;
}

export interface SessionInfo {
  admin?: Admin;
  authenticated: boolean;
  csrf_token?: string;
}

export interface APIToken {
  id: TokenID;
  name: string;
  scope?: string;
  prefix: string;
  created_at: string;
  expires_at?: string;
  last_used_at?: string;
  revoked_at?: string;
}

export interface Node {
  id: NodeID;
  name: string;
  status: NodeStatus;
  draining: boolean;
  is_local: boolean;
  address?: string;
  proxy_port?: number;
  agent_version?: string;
  os?: string;
  arch?: string;
  connection_hint?: string;
  last_seen_at?: string;
  created_at: string;
  updated_at: string;
}

export interface Project {
  id: ProjectID;
  name: string;
  slug: string;
  network?: string;
  created_at: string;
}

export interface Environment {
  id: EnvironmentID;
  project_id: ProjectID;
  name: string;
  slug: string;
  network?: string;
  created_at: string;
}

export interface Service {
  id: ServiceID;
  project_id: ProjectID;
  environment_id: EnvironmentID;
  name: string;
  slug: string;
  type: ServiceType;
  source: SourceType;
  image?: string;
  repo_url?: string;
  git_ref?: string;
  build_path?: string;
  start_cmd?: string;
  container_port: number;
  health_path: string;
  replicas: number;
  desired_release_id?: ReleaseID;
  active_release_id?: ReleaseID;
  engine?: string;
  data_path?: string;
  node_id?: NodeID;
  created_at: string;
  updated_at: string;
}

export interface Operation {
  id: OperationID;
  operation_id?: OperationID;
  backup_id?: BackupID;
  service_id: ServiceID;
  project_id?: ProjectID;
  environment_id?: EnvironmentID;
  kind: string;
  status: OperationStatus;
  stage: string;
  progress?: { stage?: string; current?: number; total?: number };
  target_release_id?: ReleaseID;
  previous_release_id?: ReleaseID;
  rollback_of?: ReleaseID;
  target_replicas?: number;
  purge_data?: boolean;
  failure_reason?: string;
  error_code?: string;
  message?: string;
  created_at: string;
  updated_at: string;
  started_at?: string;
  finished_at?: string;
}

export interface OperationEvent {
  id: number;
  operation_id: OperationID;
  kind: string;
  stage: string;
  status?: OperationStatus;
  progress?: { stage?: string; current?: number; total?: number };
  message?: string;
  failure_reason?: string;
  created_at: string;
}

export interface ReleaseAttachment {
  id?: AttachmentID;
  provider_id?: ServiceID;
  env_key: string;
}

export interface Release {
  id: ReleaseID;
  service_id: ServiceID;
  image?: string;
  image_digest?: string;
  source?: SourceType;
  git_commit?: string;
  repo_url?: string;
  git_ref?: string;
  build_path?: string;
  start_cmd?: string;
  container_port?: number;
  health_path?: string;
  replicas?: number;
  engine?: string;
  data_path?: string;
  status: ReleaseStatus;
  message?: string;
  attachments?: ReleaseAttachment[];
  rollback_of?: ReleaseID;
  created_at: string;
}

export interface EnvVar {
  key: string;
  secret: boolean;
  updated_at: string;
}

export interface Domain {
  id: DomainID;
  service_id?: ServiceID;
  hostname: string;
  managed: boolean;
  type?: string;
  status?: DomainStatus;
  dns_verification_target?: string;
  dns_instructions?: string;
  certificate_status?: CertificateStatus;
  certificate_expires_at?: string;
  certificate_error?: string;
  created_at?: string;
  updated_at?: string;
}

export interface Attachment {
  id: AttachmentID;
  service_id: ServiceID;
  provider_id: ServiceID;
  env_key: string;
  created_at: string;
}

export interface Backup {
  id: BackupID;
  service_id: ServiceID;
  filename: string;
  size_bytes: number;
  created_at: string;
}

export interface MetricPoint {
  sampled_at: string;
  cpu_percent: number;
  mem_used_bytes: number;
  mem_limit_bytes: number;
  network_rx_bytes: number;
  network_tx_bytes: number;
  restart_count: number;
}

export interface WebhookInfo {
  service_id?: ServiceID;
  endpoint_url?: string;
  ref?: string;
  secret_configured?: boolean;
  secret?: string;
  created_at?: string;
  updated_at?: string;
  rotated_at?: string;
}

export interface Page<T> {
  items?: T[];
  next_cursor?: string;
}
