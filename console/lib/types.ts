export type ProjectID = string;
export type EnvironmentID = string;
export type ServiceID = string;
export type OperationID = string;
export type ReleaseID = string;
export type DomainID = string;
export type AttachmentID = string;
export type BackupID = string;
export type TokenID = string;

export type OperationStatus = "pending" | "running" | "succeeded" | "failed" | "cancelled";

export interface Admin {
  id: string;
  username: string;
}

export interface SessionInfo {
  admin?: Admin;
  authenticated: boolean;
  csrf_token?: string;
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
  type: string;
  source: string;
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
  created_at: string;
  updated_at: string;
}

export interface Operation {
  id: OperationID;
  operation_id?: OperationID;
  backup_id?: BackupID;
  service_id: ServiceID;
  kind: string;
  status: OperationStatus;
  stage: string;
  target_release_id?: ReleaseID;
  rollback_of?: ReleaseID;
  target_replicas?: number;
  purge_data?: boolean;
  failure_reason?: string;
  error_code?: string;
  message?: string;
  created_at: string;
  updated_at: string;
  finished_at?: string;
}

export interface OperationEvent {
  id: number;
  operation_id: OperationID;
  kind: string;
  stage: string;
  status?: OperationStatus;
  message?: string;
  created_at: string;
}

export interface Release {
  id: ReleaseID;
  service_id: ServiceID;
  image?: string;
  source?: string;
  status: string;
  rollback_of?: ReleaseID;
  created_at: string;
  message?: string;
}

export interface EnvVar {
  key: string;
  secret: boolean;
  updated_at: string;
}

export interface Domain {
  id: DomainID;
  hostname: string;
  managed: boolean;
  domain_type?: string;
  status?: string;
  dns_verification_target?: string;
  dns_instructions?: string;
  certificate_status?: string;
  certificate_expires_at?: string;
  certificate_error?: string;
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
  endpoint_url?: string;
  ref?: string;
  secret?: string;
}

export interface Page<T> {
  items?: T[];
  next_cursor?: string;
}
