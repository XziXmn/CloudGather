PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS schema_migrations (
  version     INTEGER PRIMARY KEY,
  applied_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS kv_config (
  namespace   TEXT NOT NULL,
  key         TEXT NOT NULL,
  value_json  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  PRIMARY KEY (namespace, key)
);

CREATE TABLE IF NOT EXISTS storages (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL UNIQUE,
  driver_type  TEXT NOT NULL,
  config_json  TEXT NOT NULL,
  enabled      INTEGER NOT NULL DEFAULT 1,
  health_state TEXT NOT NULL DEFAULT 'online',
  last_ping_ms INTEGER NOT NULL DEFAULT 0,
  used_pct     INTEGER NOT NULL DEFAULT 0,
  used_label   TEXT NOT NULL DEFAULT '',
  mount_guard  INTEGER NOT NULL DEFAULT 0,
  last_error   TEXT NOT NULL DEFAULT '',
  updated_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pipelines (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL,
  steps_json      TEXT NOT NULL, -- ["backup","strm","metadata","refresh"]
  enabled         INTEGER NOT NULL DEFAULT 1,
  status          TEXT NOT NULL DEFAULT 'idle',
  active_step     TEXT NOT NULL DEFAULT '',
  schedule_mode   TEXT NOT NULL DEFAULT 'cron',
  schedule_text   TEXT NOT NULL DEFAULT '每天 03:17',
  cron_expr       TEXT NOT NULL DEFAULT '17 3 * * *',
  src_storage_id  TEXT NOT NULL,
  src_path        TEXT NOT NULL DEFAULT '/',
  mid_storage_id  TEXT NOT NULL DEFAULT '',
  mid_path        TEXT NOT NULL DEFAULT '',
  dst_storage_id  TEXT NOT NULL,
  dst_path        TEXT NOT NULL DEFAULT '/',
  options_json    TEXT NOT NULL DEFAULT '{}',
  last_run        TEXT NOT NULL DEFAULT '从未运行',
  next_run        TEXT NOT NULL DEFAULT '',
  updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
  id             TEXT PRIMARY KEY,
  pipeline_id    TEXT NOT NULL,
  pipeline_name  TEXT NOT NULL,
  trigger_source TEXT NOT NULL DEFAULT 'manual',
  subpath        TEXT NOT NULL DEFAULT '',
  status         TEXT NOT NULL, -- running|ok|error|cancelled
  ok_count       INTEGER NOT NULL DEFAULT 0,
  skip_count     INTEGER NOT NULL DEFAULT 0,
  fail_count     INTEGER NOT NULL DEFAULT 0,
  bytes_total    INTEGER NOT NULL DEFAULT 0,
  empty_run      INTEGER NOT NULL DEFAULT 0,
  detail         TEXT NOT NULL DEFAULT '',
  error_message  TEXT NOT NULL DEFAULT '',
  started_at     TEXT NOT NULL,
  finished_at    TEXT NOT NULL DEFAULT '',
  duration_text  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_runs_pipeline_started ON runs(pipeline_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_runs_started ON runs(started_at DESC);

CREATE TABLE IF NOT EXISTS run_logs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id      TEXT NOT NULL DEFAULT '',
  pipeline_id TEXT NOT NULL DEFAULT '',
  task_label  TEXT NOT NULL,
  level       TEXT NOT NULL, -- info|ok|warn|err
  message     TEXT NOT NULL,
  created_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_run_logs_run_id ON run_logs(run_id);

CREATE TABLE IF NOT EXISTS file_states (
  pipeline_id  TEXT NOT NULL,
  rel_path     TEXT NOT NULL,
  remote_fid   TEXT NOT NULL DEFAULT '',
  remote_path  TEXT NOT NULL DEFAULT '',
  size         INTEGER NOT NULL DEFAULT 0,
  mtime_ns     INTEGER NOT NULL DEFAULT 0,
  content_hash TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'SYNCED',
  updated_at   TEXT NOT NULL,
  PRIMARY KEY (pipeline_id, rel_path)
);
CREATE INDEX IF NOT EXISTS idx_file_states_pipeline_fid ON file_states(pipeline_id, remote_fid);

CREATE TABLE IF NOT EXISTS deletion_queue (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  pipeline_id   TEXT NOT NULL,
  pipeline_name TEXT NOT NULL DEFAULT '',
  source_path   TEXT NOT NULL,
  target_ref    TEXT NOT NULL DEFAULT '',
  expected_size INTEGER NOT NULL DEFAULT 0,
  expected_hash TEXT NOT NULL DEFAULT '',
  due_at        TEXT NOT NULL,
  status        TEXT NOT NULL DEFAULT 'ready', -- ready|blocked|deleted|dismissed
  reason        TEXT NOT NULL DEFAULT '',
  origin        TEXT NOT NULL DEFAULT 'v2_verified', -- v1_legacy_frozen|v2_verified
  updated_at    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deletion_queue_lookup ON deletion_queue(pipeline_id, source_path, status);
CREATE INDEX IF NOT EXISTS idx_deletion_queue_status_due ON deletion_queue(status, due_at);

CREATE TABLE IF NOT EXISTS plugins (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  description TEXT NOT NULL,
  enabled     INTEGER NOT NULL DEFAULT 0,
  config_json TEXT NOT NULL DEFAULT '{}',
  updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS media_assets (
  id                TEXT PRIMARY KEY,
  media_type        TEXT NOT NULL, -- movie|tv|episode|strm|other
  title             TEXT NOT NULL,
  original_title    TEXT NOT NULL DEFAULT '',
  year              INTEGER NOT NULL DEFAULT 0,
  season_num        INTEGER NOT NULL DEFAULT 0,
  episode_num       INTEGER NOT NULL DEFAULT 0,
  quality           TEXT NOT NULL DEFAULT '',
  local_path        TEXT NOT NULL,
  strm_target       TEXT NOT NULL DEFAULT '',
  state             TEXT NOT NULL DEFAULT 'OK', -- OK|UNMATCHED|DUPLICATE|DEAD_LINK|MISSING
  detail            TEXT NOT NULL DEFAULT '',
  updated_at        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_media_assets_state ON media_assets(state);

CREATE VIRTUAL TABLE IF NOT EXISTS media_assets_fts USING fts5(
  title, original_title, local_path, content='media_assets', content_rowid='rowid'
);

CREATE TABLE IF NOT EXISTS mcp_clients (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  token_hash  TEXT NOT NULL UNIQUE,
  token_mask  TEXT NOT NULL,
  perms_json  TEXT NOT NULL, -- ["read","run","config","clean"]
  last_used   TEXT NOT NULL DEFAULT '未使用',
  calls       INTEGER NOT NULL DEFAULT 0,
  created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS undo_journal (
  id           TEXT PRIMARY KEY,
  operation_id TEXT NOT NULL,
  actor        TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  undone_at    TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
  id         TEXT PRIMARY KEY,
  actor      TEXT NOT NULL,
  actor_kind TEXT NOT NULL, -- human|ai|system
  scope      TEXT NOT NULL,
  action     TEXT NOT NULL,
  undo_id    TEXT NOT NULL DEFAULT '',
  undone     INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC);

CREATE TABLE IF NOT EXISTS backups (
  id         TEXT PRIMARY KEY,
  path       TEXT NOT NULL,
  version    TEXT NOT NULL,
  size_bytes INTEGER NOT NULL DEFAULT 0,
  sha256     TEXT NOT NULL,
  note       TEXT NOT NULL DEFAULT '',
  verified   INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS metadata_cache (
  cache_key  TEXT PRIMARY KEY,
  provider   TEXT NOT NULL DEFAULT '',
  payload    TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_metadata_cache_exp ON metadata_cache(expires_at);
