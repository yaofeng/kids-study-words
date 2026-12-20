CREATE TABLE IF NOT EXISTS users (
  id            INTEGER PRIMARY KEY,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS children (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (user_id, name COLLATE NOCASE)
);

CREATE TABLE IF NOT EXISTS sessions (
  token_hash      TEXT PRIMARY KEY,
  user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  csrf_token      TEXT NOT NULL,
  created_at      TEXT NOT NULL,
  expires_at      TEXT NOT NULL,
  active_child_id INTEGER REFERENCES children(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS notebooks (
  id         INTEGER PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  child_id   INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  is_default INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (child_id, name COLLATE NOCASE)
);

CREATE TABLE IF NOT EXISTS words (
  id               INTEGER PRIMARY KEY,
  notebook_id      INTEGER NOT NULL REFERENCES notebooks(id) ON DELETE CASCADE,
  word             TEXT NOT NULL,
  phonetic         TEXT NOT NULL DEFAULT '',
  translation      TEXT NOT NULL DEFAULT '',
  definition       TEXT NOT NULL DEFAULT '',
  examples_json    TEXT NOT NULL DEFAULT '[]',
  proficiency      INTEGER NOT NULL DEFAULT 5 CHECK (proficiency BETWEEN 1 AND 10),
  added_at         TEXT NOT NULL,
  last_reviewed_at TEXT,
  review_count     INTEGER NOT NULL DEFAULT 0,
  UNIQUE (notebook_id, word COLLATE NOCASE)
);

CREATE INDEX IF NOT EXISTS words_due ON words(notebook_id, last_reviewed_at);

CREATE TABLE IF NOT EXISTS recall_logs (
  id                INTEGER PRIMARY KEY,
  user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  child_id          INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
  notebook_id       INTEGER REFERENCES notebooks(id) ON DELETE SET NULL,
  notebook_name     TEXT NOT NULL,
  word_id           INTEGER REFERENCES words(id) ON DELETE SET NULL,
  word              TEXT NOT NULL,
  known             INTEGER NOT NULL,
  proficiency_after INTEGER NOT NULL,
  review_count      INTEGER NOT NULL,
  reviewed_at       TEXT NOT NULL,
  round_id          TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS recall_logs_user_time ON recall_logs(user_id, reviewed_at DESC);

CREATE TABLE IF NOT EXISTS recall_summaries (
  round_id       TEXT PRIMARY KEY,
  user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  notebook_id    INTEGER NOT NULL REFERENCES notebooks(id) ON DELETE CASCADE,
  status         TEXT NOT NULL,
  comment        TEXT NOT NULL DEFAULT '',
  tips_json      TEXT NOT NULL DEFAULT '[]',
  model          TEXT NOT NULL DEFAULT '',
  prompt_version TEXT NOT NULL DEFAULT '',
  attempt_count  INTEGER NOT NULL DEFAULT 0,
  last_error     TEXT NOT NULL DEFAULT '',
  started_at     TEXT NOT NULL,
  generated_at   TEXT
);
CREATE INDEX IF NOT EXISTS recall_summaries_user_time
  ON recall_summaries(user_id, started_at DESC);

CREATE TABLE IF NOT EXISTS ai_example_cache (
  word_lower TEXT PRIMARY KEY,
  payload    TEXT NOT NULL,
  model      TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS word_groups (
  id             INTEGER PRIMARY KEY,
  notebook_id    INTEGER NOT NULL REFERENCES notebooks(id) ON DELETE CASCADE,
  name           TEXT NOT NULL,
  created_at     TEXT NOT NULL,
  last_viewed_at TEXT,
  is_system      INTEGER NOT NULL DEFAULT 0,
  UNIQUE (notebook_id, name COLLATE NOCASE)
);

CREATE INDEX IF NOT EXISTS word_groups_notebook
  ON word_groups(notebook_id, name COLLATE NOCASE);

CREATE TABLE IF NOT EXISTS word_group_members (
  group_id INTEGER NOT NULL REFERENCES word_groups(id) ON DELETE CASCADE,
  word_id  INTEGER NOT NULL REFERENCES words(id) ON DELETE CASCADE,
  PRIMARY KEY (group_id, word_id)
);

CREATE INDEX IF NOT EXISTS word_group_members_word
  ON word_group_members(word_id);

CREATE TABLE IF NOT EXISTS mcp_tokens (
  user_id      INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  token_hash   TEXT NOT NULL UNIQUE,
  created_at   TEXT NOT NULL,
  last_used_at TEXT
);

CREATE TABLE IF NOT EXISTS reports (
  id                  INTEGER PRIMARY KEY,
  user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  child_id            INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
  report_date         TEXT NOT NULL,
  status              TEXT NOT NULL,
  score               INTEGER,
  newly_learned_count INTEGER,
  comment             TEXT NOT NULL DEFAULT '',
  next_step           TEXT NOT NULL DEFAULT '',
  payload_json        TEXT NOT NULL DEFAULT '',
  model               TEXT NOT NULL DEFAULT '',
  cutoff_at           TEXT,
  revision            INTEGER NOT NULL DEFAULT 0,
  trigger             TEXT NOT NULL DEFAULT '',
  claimed_at          TEXT,
  attempt_count       INTEGER NOT NULL DEFAULT 0,
  last_attempt_status TEXT NOT NULL DEFAULT '',
  last_error          TEXT NOT NULL DEFAULT '',
  last_attempt_at     TEXT,
  generated_at        TEXT,
  updated_at          TEXT NOT NULL,
  UNIQUE (child_id, report_date)
);

CREATE TABLE IF NOT EXISTS report_recommendations (
  id            INTEGER PRIMARY KEY,
  report_id     INTEGER NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
  notebook_id   INTEGER REFERENCES notebooks(id) ON DELETE SET NULL,
  notebook_name TEXT NOT NULL,
  word_id       INTEGER REFERENCES words(id) ON DELETE SET NULL,
  word          TEXT NOT NULL,
  reason        TEXT NOT NULL,
  position      INTEGER NOT NULL,
  UNIQUE (report_id, notebook_id, word_id)
);

CREATE TABLE IF NOT EXISTS report_tips (
  id            INTEGER PRIMARY KEY,
  report_id     INTEGER NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
  notebook_id   INTEGER REFERENCES notebooks(id) ON DELETE SET NULL,
  notebook_name TEXT NOT NULL,
  word_id       INTEGER REFERENCES words(id) ON DELETE SET NULL,
  word          TEXT NOT NULL,
  phonetic      TEXT NOT NULL DEFAULT '',
  translation   TEXT NOT NULL DEFAULT '',
  tip           TEXT NOT NULL,
  position      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS report_tips_report ON report_tips(report_id);

CREATE INDEX IF NOT EXISTS reports_user_date ON reports(user_id, report_date DESC);
CREATE INDEX IF NOT EXISTS report_recommendations_report ON report_recommendations(report_id);
CREATE INDEX IF NOT EXISTS recall_logs_word_time ON recall_logs(word_id, reviewed_at);

CREATE TABLE IF NOT EXISTS report_agent_runs (
  id              INTEGER PRIMARY KEY,
  run_id          TEXT NOT NULL UNIQUE,
  user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  child_id        INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
  report_date     TEXT NOT NULL,
  trigger         TEXT NOT NULL,
  cutoff_at       TEXT NOT NULL,
  idempotency_key TEXT NOT NULL,
  status          TEXT NOT NULL,
  model           TEXT NOT NULL DEFAULT '',
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  trace_json      TEXT NOT NULL DEFAULT '',
  error_code      TEXT NOT NULL DEFAULT '',
  result_hash     TEXT NOT NULL DEFAULT '',
  report_id       INTEGER REFERENCES reports(id) ON DELETE SET NULL,
  revision        INTEGER NOT NULL DEFAULT 0,
  UNIQUE (child_id, idempotency_key)
);

CREATE TABLE IF NOT EXISTS chat_sessions (
  id         TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  child_id   INTEGER NOT NULL REFERENCES children(id) ON DELETE CASCADE,
  title      TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_sessions_user_activity
  ON chat_sessions(user_id, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS chat_messages (
  id          INTEGER PRIMARY KEY,
  session_id  TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  role        TEXT NOT NULL,
  blocks_json TEXT NOT NULL DEFAULT '[]',
  status      TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  UNIQUE (session_id, seq)
);

CREATE TABLE IF NOT EXISTS chat_runs (
  id                INTEGER PRIMARY KEY,
  run_id            TEXT NOT NULL UNIQUE,
  session_id        TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_message_id   INTEGER NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
  idempotency_key   TEXT NOT NULL,
  auth_session_hash TEXT NOT NULL,
  retry_of_run_id   TEXT NOT NULL DEFAULT '',
  status            TEXT NOT NULL,
  model             TEXT NOT NULL DEFAULT '',
  error_code        TEXT NOT NULL DEFAULT '',
  started_at        TEXT NOT NULL,
  finished_at       TEXT,
  UNIQUE (session_id, idempotency_key)
);
CREATE UNIQUE INDEX IF NOT EXISTS chat_runs_active
  ON chat_runs(session_id) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS chat_runs_session_started
  ON chat_runs(session_id, started_at DESC);

CREATE TABLE IF NOT EXISTS chat_run_events (
  run_id       TEXT NOT NULL REFERENCES chat_runs(run_id) ON DELETE CASCADE,
  seq          INTEGER NOT NULL,
  payload_json TEXT NOT NULL,
  created_at   TEXT NOT NULL,
  PRIMARY KEY (run_id, seq)
);

CREATE TABLE IF NOT EXISTS chat_proposals (
  id                TEXT PRIMARY KEY,
  user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id        TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  run_id            TEXT NOT NULL REFERENCES chat_runs(run_id) ON DELETE CASCADE,
  auth_session_hash TEXT NOT NULL,
  tool_name         TEXT NOT NULL,
  args_json         TEXT NOT NULL,
  args_digest       TEXT NOT NULL,
  summary_json      TEXT NOT NULL,
  status            TEXT NOT NULL,
  idempotency_key   TEXT NOT NULL UNIQUE,
  expires_at        TEXT NOT NULL,
  result_json       TEXT NOT NULL DEFAULT '',
  created_at        TEXT NOT NULL,
  decided_at        TEXT
);
CREATE INDEX IF NOT EXISTS chat_proposals_run ON chat_proposals(run_id, created_at);
CREATE INDEX IF NOT EXISTS chat_proposals_session ON chat_proposals(session_id);