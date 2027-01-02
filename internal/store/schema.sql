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
CREATE INDEX IF NOT EXISTS idx_run_logs_created ON run_logs(created_at);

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
CREATE INDEX IF NOT EXISTS idx_file_states_pipeline_status ON file_states(pipeline_id, status);
CREATE INDEX IF NOT EXISTS idx_file_states_fid ON file_states(remote_fid);
CREATE INDEX IF NOT EXISTS idx_file_states_rel ON file_states(rel_path);

CREATE TABLE IF NOT EXISTS deletion_queue (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  pipeline_id     TEXT NOT NULL,
  pipeline_name   TEXT NOT NULL DEFAULT '',
  source_path     TEXT NOT NULL,
  target_ref      TEXT NOT NULL DEFAULT '',
  expected_size   INTEGER NOT NULL DEFAULT 0,
  expected_hash   TEXT NOT NULL DEFAULT '',
  source_file_id  TEXT NOT NULL DEFAULT '',
  source_size     INTEGER NOT NULL DEFAULT -1,
  source_mtime_ns INTEGER NOT NULL DEFAULT 0,
  source_hash     TEXT NOT NULL DEFAULT '',
  source_hash_alg TEXT NOT NULL DEFAULT '',
  target_file_id  TEXT NOT NULL DEFAULT '',
  target_hash     TEXT NOT NULL DEFAULT '',
  target_hash_alg TEXT NOT NULL DEFAULT '',
  meta_json       TEXT NOT NULL DEFAULT '{}',
  due_at          TEXT NOT NULL,
  status          TEXT NOT NULL DEFAULT 'ready', -- ready|verifying|deleting|blocked|deleted|dismissed
  reason          TEXT NOT NULL DEFAULT '',
  origin          TEXT NOT NULL DEFAULT 'v2_verified', -- v1_legacy_frozen|v2_verified|sub_upgrade
  updated_at      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deletion_queue_lookup ON deletion_queue(pipeline_id, source_path, status);
CREATE INDEX IF NOT EXISTS idx_deletion_queue_status_due ON deletion_queue(status, due_at);
CREATE INDEX IF NOT EXISTS idx_deletion_queue_status_updated ON deletion_queue(status, updated_at);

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
CREATE INDEX IF NOT EXISTS idx_media_assets_state_title ON media_assets(state, title);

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
CREATE INDEX IF NOT EXISTS idx_undo_journal_created ON undo_journal(created_at);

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
CREATE INDEX IF NOT EXISTS idx_audit_created_asc ON audit_logs(created_at ASC);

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
CREATE INDEX IF NOT EXISTS idx_backups_created_at ON backups(created_at DESC);

CREATE TABLE IF NOT EXISTS metadata_cache (
  cache_key  TEXT PRIMARY KEY,
  provider   TEXT NOT NULL DEFAULT '',
  payload    TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_metadata_cache_exp ON metadata_cache(expires_at);

-- ---------------- Subscriptions & Multi-Source Discovery (M2/M3) ----------------

CREATE TABLE IF NOT EXISTS subscriptions (
  id                     TEXT PRIMARY KEY,
  title                  TEXT NOT NULL,
  aliases_json           TEXT NOT NULL DEFAULT '[]',
  media_type             TEXT NOT NULL DEFAULT 'tv',       -- tv|anime|variety|movie
  year                   INTEGER NOT NULL DEFAULT 0,
  season_num             INTEGER NOT NULL DEFAULT 1,
  tmdb_id                INTEGER NOT NULL DEFAULT 0,
  bgm_id                 INTEGER NOT NULL DEFAULT 0,
  douban_id              TEXT NOT NULL DEFAULT '',
  imdb_id                TEXT NOT NULL DEFAULT '',
  primary_storage_id     TEXT NOT NULL,
  primary_dst_path       TEXT NOT NULL,
  secondary_storage_id   TEXT NOT NULL DEFAULT '',
  secondary_dst_path     TEXT NOT NULL DEFAULT '',
  routing_policy         TEXT NOT NULL DEFAULT 'prefer_primary', -- prefer_primary|match_source_drive|mirror_both
  linked_pipeline_id     TEXT NOT NULL DEFAULT '',
  auto_mode              TEXT NOT NULL DEFAULT 'auto',           -- auto|ask_first
  zh_only                INTEGER NOT NULL DEFAULT 1,
  min_quality            TEXT NOT NULL DEFAULT '1080p',          -- all|4k|1080p|720p
  min_seeds              INTEGER NOT NULL DEFAULT 5,
  allow_upgrade          INTEGER NOT NULL DEFAULT 0,
  schedule_override_json TEXT NOT NULL DEFAULT '{}',
  poster_url             TEXT NOT NULL DEFAULT '',
  backdrop_url           TEXT NOT NULL DEFAULT '',
  vote_average           REAL NOT NULL DEFAULT 0,
  overview               TEXT NOT NULL DEFAULT '',
  keyword                TEXT NOT NULL DEFAULT '',
  quality                TEXT NOT NULL DEFAULT '',
  resolution             TEXT NOT NULL DEFAULT '',
  effect                 TEXT NOT NULL DEFAULT '',
  include_regex          TEXT NOT NULL DEFAULT '',
  exclude_regex          TEXT NOT NULL DEFAULT '',
  filter_group_ids_json  TEXT NOT NULL DEFAULT '[]',
  custom_words           TEXT NOT NULL DEFAULT '',
  source_sites_json      TEXT NOT NULL DEFAULT '[]',
  start_episode          INTEGER NOT NULL DEFAULT 1,
  total_episode          INTEGER NOT NULL DEFAULT 0,
  manual_total_episode   INTEGER NOT NULL DEFAULT 0,
  lack_episode           INTEGER NOT NULL DEFAULT 0,
  episode_group          TEXT NOT NULL DEFAULT '',
  search_interval_hours  INTEGER NOT NULL DEFAULT 0,
  best_version_full      INTEGER NOT NULL DEFAULT 0,
  current_priority       INTEGER NOT NULL DEFAULT 0,
  original_lang          TEXT NOT NULL DEFAULT '',
  status                 TEXT NOT NULL DEFAULT 'airing',         -- airing|completed|paused
  window_state           TEXT NOT NULL DEFAULT 'UPCOMING',       -- UPCOMING|WINDOW_ACTIVE|CAUGHT_UP|MISSING_ALERT|COMPLETED
  window_retry_count     INTEGER NOT NULL DEFAULT 0,
  last_check_at          TEXT NOT NULL DEFAULT '',
  next_check_at          TEXT NOT NULL DEFAULT '',
  last_error             TEXT NOT NULL DEFAULT '',
  last_mirror_status     TEXT NOT NULL DEFAULT '',
  last_mirror_note       TEXT NOT NULL DEFAULT '',
  last_mirror_at         TEXT NOT NULL DEFAULT '',
  created_at             TEXT NOT NULL,
  updated_at             TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_due ON subscriptions(status, next_check_at);

CREATE TABLE IF NOT EXISTS subscription_sources (
  id                 TEXT PRIMARY KEY,
  subscription_id    TEXT NOT NULL,
  source_type        TEXT NOT NULL,                 -- share_guangya|share_123|hgeme_detail|magnet_set
  source_url         TEXT NOT NULL,
  pass_code          TEXT NOT NULL DEFAULT '',
  label              TEXT NOT NULL DEFAULT '',
  snapshot_json      TEXT NOT NULL DEFAULT '{}',
  status             TEXT NOT NULL DEFAULT 'active',-- active|expired|disabled_self_share|manual_disabled
  fail_count         INTEGER NOT NULL DEFAULT 0,
  last_checked_at    TEXT NOT NULL DEFAULT '',
  last_new_item_at   TEXT NOT NULL DEFAULT '',
  last_error         TEXT NOT NULL DEFAULT '',
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  UNIQUE(subscription_id, source_type, source_url),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_sources_sub ON subscription_sources(subscription_id, status);

CREATE TABLE IF NOT EXISTS subscription_episodes (
  id                   TEXT PRIMARY KEY,
  subscription_id      TEXT NOT NULL,
  season_num           INTEGER NOT NULL,
  episode_num          INTEGER NOT NULL,
  title                TEXT NOT NULL DEFAULT '',
  air_date             TEXT NOT NULL DEFAULT '',
  status               TEXT NOT NULL DEFAULT 'upcoming', -- upcoming|missing|offline_pending|saved|verified
  target_storage_id    TEXT NOT NULL DEFAULT '',
  landed_path          TEXT NOT NULL DEFAULT '',
  landed_file_id       TEXT NOT NULL DEFAULT '',
  landed_size          INTEGER NOT NULL DEFAULT 0,
  quality_rank         INTEGER NOT NULL DEFAULT 9,       -- 0=4K 1=1080P 2=720P 3=其他 9=未知
  has_zh_sub           INTEGER NOT NULL DEFAULT 0,
  priority             INTEGER NOT NULL DEFAULT 0,       -- 0..100 规则组优先级（100 达顶）
  missing_strikes      INTEGER NOT NULL DEFAULT 0,
  source_origin        TEXT NOT NULL DEFAULT '',
  updated_at           TEXT NOT NULL,
  UNIQUE(subscription_id, season_num, episode_num),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_eps_lookup ON subscription_episodes(subscription_id, status, air_date);

CREATE TABLE IF NOT EXISTS subscription_candidates (
  id                  TEXT PRIMARY KEY,
  subscription_id     TEXT NOT NULL,
  fingerprint         TEXT NOT NULL,
  origin              TEXT NOT NULL,                 -- old_share|old_detail|tg|hgeme
  origin_ref          TEXT NOT NULL DEFAULT '',
  kind                TEXT NOT NULL,                 -- share_guangya|share_123|magnet
  title               TEXT NOT NULL,
  url                 TEXT NOT NULL,
  pass_code           TEXT NOT NULL DEFAULT '',
  info_hash           TEXT NOT NULL DEFAULT '',
  share_file_ids_json TEXT NOT NULL DEFAULT '[]',
  episodes_json       TEXT NOT NULL DEFAULT '[]',
  has_zh_sub          INTEGER NOT NULL DEFAULT 0,
  quality_rank        INTEGER NOT NULL DEFAULT 3,
  size_bytes          INTEGER NOT NULL DEFAULT 0,
  seeds               INTEGER NOT NULL DEFAULT -1,
  activity_label      TEXT NOT NULL DEFAULT '',
  confidence          REAL NOT NULL DEFAULT 0,
  score               REAL NOT NULL DEFAULT 0,
  status              TEXT NOT NULL DEFAULT 'pending_approval', -- pending_approval|needs_ai_review|approved|executed|rejected|failed
  decision_note       TEXT NOT NULL DEFAULT '',
  raw_meta_json       TEXT NOT NULL DEFAULT '{}',
  created_at          TEXT NOT NULL,
  updated_at          TEXT NOT NULL,
  UNIQUE(subscription_id, fingerprint),
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_cand_sub ON subscription_candidates(subscription_id, status, score DESC);
CREATE INDEX IF NOT EXISTS idx_sub_cand_status_updated ON subscription_candidates(status, updated_at);

CREATE TABLE IF NOT EXISTS subscription_offline_jobs (
  id              TEXT PRIMARY KEY,
  subscription_id TEXT NOT NULL,
  candidate_id    TEXT NOT NULL DEFAULT '',
  storage_id      TEXT NOT NULL,
  provider        TEXT NOT NULL,                 -- guangya|pan123
  remote_task_id  TEXT NOT NULL,
  magnet_url      TEXT NOT NULL,
  target_dir      TEXT NOT NULL,
  episodes_json   TEXT NOT NULL DEFAULT '[]',
  status          TEXT NOT NULL DEFAULT 'pending', -- pending|running|completed|failed|archived
  progress        INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT NOT NULL DEFAULT '',
  pre_snapshot_json TEXT NOT NULL DEFAULT '{}',
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  FOREIGN KEY (subscription_id) REFERENCES subscriptions(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_sub_offline_active ON subscription_offline_jobs(status, updated_at);
CREATE INDEX IF NOT EXISTS idx_sub_offline_sub_updated ON subscription_offline_jobs(subscription_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_sub_offline_updated ON subscription_offline_jobs(updated_at DESC);

CREATE TABLE IF NOT EXISTS tg_source_channels (
  id              TEXT PRIMARY KEY,
  chat_ref        TEXT NOT NULL UNIQUE,
  title           TEXT NOT NULL DEFAULT '',
  drive_tags_json TEXT NOT NULL DEFAULT '["guangya","123","magnet"]',
  priority        INTEGER NOT NULL DEFAULT 100,
  enabled         INTEGER NOT NULL DEFAULT 1,
  last_cursor_iso TEXT NOT NULL DEFAULT '',
  backfill_before_id TEXT NOT NULL DEFAULT '',
  backfill_high_id INTEGER NOT NULL DEFAULT 0,
  last_checked_at TEXT NOT NULL DEFAULT '',
  last_error      TEXT NOT NULL DEFAULT '',
  updated_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS filter_rule_groups (
  id                 TEXT PRIMARY KEY,
  name               TEXT NOT NULL UNIQUE,
  media_type         TEXT NOT NULL DEFAULT '',     -- ''(全部)|movie|tv|anime|variety
  category           TEXT NOT NULL DEFAULT '',
  rule_string        TEXT NOT NULL DEFAULT '',
  is_default_sub     INTEGER NOT NULL DEFAULT 0,
  is_default_upgrade INTEGER NOT NULL DEFAULT 0,
  sort_order         INTEGER NOT NULL DEFAULT 100,
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_filter_rule_groups_sort ON filter_rule_groups(sort_order, name);

CREATE TABLE IF NOT EXISTS subscription_history (
  id                   TEXT PRIMARY KEY,
  original_sub_id      TEXT NOT NULL DEFAULT '',
  title                TEXT NOT NULL,
  aliases_json         TEXT NOT NULL DEFAULT '[]',
  media_type           TEXT NOT NULL DEFAULT 'tv',
  year                 INTEGER NOT NULL DEFAULT 0,
  season_num           INTEGER NOT NULL DEFAULT 1,
  tmdb_id              INTEGER NOT NULL DEFAULT 0,
  bgm_id               INTEGER NOT NULL DEFAULT 0,
  douban_id            TEXT NOT NULL DEFAULT '',
  imdb_id              TEXT NOT NULL DEFAULT '',
  poster_url           TEXT NOT NULL DEFAULT '',
  backdrop_url         TEXT NOT NULL DEFAULT '',
  vote_average         REAL NOT NULL DEFAULT 0,
  overview             TEXT NOT NULL DEFAULT '',
  episode_group        TEXT NOT NULL DEFAULT '',
  start_episode        INTEGER NOT NULL DEFAULT 1,
  total_episode        INTEGER NOT NULL DEFAULT 0,
  primary_storage_id   TEXT NOT NULL DEFAULT '',
  primary_dst_path     TEXT NOT NULL DEFAULT '',
  secondary_storage_id TEXT NOT NULL DEFAULT '',
  secondary_dst_path   TEXT NOT NULL DEFAULT '',
  routing_policy       TEXT NOT NULL DEFAULT 'prefer_primary',
  linked_pipeline_id   TEXT NOT NULL DEFAULT '',
  allow_upgrade        INTEGER NOT NULL DEFAULT 0,
  best_version_full    INTEGER NOT NULL DEFAULT 0,
  final_priority       INTEGER NOT NULL DEFAULT 0,
  filter_snapshot_json TEXT NOT NULL DEFAULT '{}',
  archive_reason       TEXT NOT NULL DEFAULT 'completed', -- completed|manual
  completed_at         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sub_history_time ON subscription_history(media_type, completed_at DESC);
CREATE INDEX IF NOT EXISTS idx_sub_history_completed ON subscription_history(completed_at DESC);
CREATE INDEX IF NOT EXISTS idx_sub_history_orig_completed ON subscription_history(original_sub_id, completed_at DESC);
CREATE INDEX IF NOT EXISTS idx_runs_status ON runs(status);

CREATE TABLE IF NOT EXISTS proxy_logs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  ts          INTEGER NOT NULL,
  time_text   TEXT NOT NULL,
  level       TEXT NOT NULL,
  kind        TEXT NOT NULL,
  instance    TEXT NOT NULL,
  method      TEXT NOT NULL,
  path        TEXT NOT NULL,
  client      TEXT NOT NULL DEFAULT '',
  status      INTEGER NOT NULL DEFAULT 0,
  cache_tag   TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  detail      TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS cloud_offline_post_jobs (
  id             TEXT PRIMARY KEY,
  storage_id     TEXT NOT NULL,
  remote_task_id TEXT NOT NULL,
  title          TEXT NOT NULL DEFAULT '',
  source_url     TEXT NOT NULL DEFAULT '',
  target_dir     TEXT NOT NULL,
  pre_files_json TEXT NOT NULL DEFAULT '[]',
  auto_organize  INTEGER NOT NULL DEFAULT 1,
  auto_scrape    INTEGER NOT NULL DEFAULT 1,
  status         TEXT NOT NULL DEFAULT 'pending', -- pending|running|organizing|completed|failed
  progress       INTEGER NOT NULL DEFAULT 0,
  last_error     TEXT NOT NULL DEFAULT '',
  result_summary TEXT NOT NULL DEFAULT '',
  created_at     TEXT NOT NULL,
  updated_at     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cloud_offline_post_active ON cloud_offline_post_jobs(status, updated_at);
CREATE INDEX IF NOT EXISTS idx_cloud_offline_post_storage ON cloud_offline_post_jobs(storage_id, updated_at DESC);
