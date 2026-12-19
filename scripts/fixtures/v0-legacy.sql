CREATE TABLE projects (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  network TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE services (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  slug TEXT NOT NULL,
  type TEXT NOT NULL,
  source TEXT NOT NULL,
  image TEXT,
  repo_url TEXT,
  git_ref TEXT,
  build_path TEXT,
  start_cmd TEXT,
  container_port INTEGER NOT NULL DEFAULT 80,
  health_path TEXT NOT NULL DEFAULT '/',
  replicas INTEGER NOT NULL DEFAULT 1,
  desired_release_id TEXT,
  active_release_id TEXT,
  engine TEXT,
  created_at TIMESTAMP NOT NULL,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE(project_id, slug)
);
CREATE TABLE releases (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  image TEXT NOT NULL,
  source TEXT NOT NULL,
  git_commit TEXT,
  status TEXT NOT NULL,
  message TEXT,
  env_snapshot TEXT,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE env_vars (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  key TEXT NOT NULL,
  sealed TEXT NOT NULL,
  secret INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMP NOT NULL,
  UNIQUE(service_id, key)
);
CREATE TABLE domains (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  hostname TEXT NOT NULL UNIQUE,
  managed INTEGER NOT NULL DEFAULT 1,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE attachments (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  provider_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  env_key TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL
);
CREATE TABLE deploy_events (
  id TEXT PRIMARY KEY,
  service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
  release_id TEXT,
  kind TEXT NOT NULL,
  status TEXT NOT NULL,
  message TEXT,
  created_at TIMESTAMP NOT NULL
);
INSERT INTO projects (id,name,slug,network,created_at) VALUES ('prj_legacy','Legacy App','legacy','flotilla-legacy','2026-01-01 00:00:00');
INSERT INTO services (id,project_id,name,slug,type,source,image,repo_url,git_ref,start_cmd,container_port,health_path,replicas,desired_release_id,active_release_id,engine,created_at,updated_at) VALUES ('svc_legacy','prj_legacy','Web','web','web','image','nginx:1.27-alpine','https://example.com/legacy.git','main','--port=8080',8080,'/ready',2,'rel_legacy','rel_legacy','','2026-01-01 00:00:00','2026-01-01 00:00:00');
INSERT INTO services (id,project_id,name,slug,type,source,image,container_port,health_path,replicas,engine,created_at,updated_at) VALUES ('svc_db','prj_legacy','DB','db','database','image','postgres:16-alpine',5432,'/',1,'postgres','2026-01-01 00:00:00','2026-01-01 00:00:00');
INSERT INTO releases (id,service_id,image,source,status,env_snapshot,created_at) VALUES ('rel_legacy','svc_legacy','nginx:1.27-alpine','image','active','sealed-snapshot-value','2026-01-01 00:00:00');
INSERT INTO env_vars (id,service_id,key,sealed,secret,updated_at) VALUES ('env_legacy','svc_legacy','LEGACY_KEY','sealed-env-value',1,'2026-01-01 00:00:00');
INSERT INTO domains (id,service_id,hostname,managed,created_at) VALUES ('dom_legacy','svc_legacy','legacy.example.com',1,'2026-01-01 00:00:00');
INSERT INTO attachments (id,service_id,provider_id,env_key,created_at) VALUES ('att_legacy','svc_legacy','svc_db','DATABASE_URL','2026-01-01 00:00:00');
INSERT INTO deploy_events (id,service_id,release_id,kind,status,created_at) VALUES ('evt_legacy','svc_legacy','rel_legacy','deploy','succeeded','2026-01-01 00:00:00');
