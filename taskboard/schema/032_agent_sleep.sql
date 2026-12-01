-- 032: agent の眠り(ADR 0010 の段 A)。
-- agents.state に sleeping(pane は無いが、届け物があれば仕組みが起こしてよい)と waking(起こしている途中で、まだ届けられない)を足す。
-- 眠らせたときの置き場所(sleep_workspace_id / sleep_tab_id。戻す先の手がかり)と、眠った・起きた時刻、起こされた回数を持つ。
-- agent_ops.op に sleep / wake を足す。agent ごとの借用(agent_leases)を足す。CHECK 制約は作り直しでしか変えられない。
CREATE TABLE agents_new (
  herdr_session      TEXT NOT NULL,
  name               TEXT NOT NULL,
  kind               TEXT NOT NULL DEFAULT 'claude',
  cwd                TEXT,
  model              TEXT,
  role               TEXT,
  session_id         TEXT,
  pane_id            TEXT,
  state              TEXT NOT NULL CHECK (state IN ('running','sleeping','waking','stopped')),
  killable           TEXT NOT NULL DEFAULT 'unknown' CHECK (killable IN ('yes','no','unknown')),
  killable_reason    TEXT,
  killable_by        TEXT,
  killable_at        TEXT,
  killable_session   TEXT,
  created_by         TEXT NOT NULL,
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL,
  stopped_at         TEXT,
  spawned_by         TEXT,
  spawn_task         TEXT,
  team               TEXT,
  sleep_workspace_id TEXT,
  sleep_tab_id       TEXT,
  slept_at           TEXT,
  woke_at            TEXT,
  wake_count         INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (herdr_session, name)
);
INSERT INTO agents_new (herdr_session, name, kind, cwd, model, role, session_id, pane_id, state, killable, killable_reason, killable_by,
                        killable_at, killable_session, created_by, created_at, updated_at, stopped_at, spawned_by, spawn_task, team)
  SELECT herdr_session, name, kind, cwd, model, role, session_id, pane_id, state, killable, killable_reason, killable_by,
         killable_at, killable_session, created_by, created_at, updated_at, stopped_at, spawned_by, spawn_task, team FROM agents;
DROP TABLE agents;
ALTER TABLE agents_new RENAME TO agents;
CREATE INDEX IF NOT EXISTS agents_spawned_by ON agents(herdr_session, spawned_by);

CREATE TABLE agent_ops_new (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  op            TEXT NOT NULL CHECK (op IN ('new','stop','revive','compact','slash','sleep','wake')),
  target        TEXT NOT NULL,
  args          TEXT NOT NULL DEFAULT '{}',
  requested_by  TEXT NOT NULL,
  status        TEXT NOT NULL CHECK (status IN ('pending','done','failed','rejected')),
  result        TEXT,
  created_at    TEXT NOT NULL,
  decided_at    TEXT,
  herdr_session TEXT NOT NULL DEFAULT ''
);
INSERT INTO agent_ops_new (id, op, target, args, requested_by, status, result, created_at, decided_at, herdr_session)
  SELECT id, op, target, args, requested_by, status, result, created_at, decided_at, herdr_session FROM agent_ops;
DROP TABLE agent_ops;
ALTER TABLE agent_ops_new RENAME TO agent_ops;
CREATE INDEX IF NOT EXISTS agent_ops_status ON agent_ops(status);
CREATE INDEX IF NOT EXISTS agent_ops_session ON agent_ops(herdr_session, status);
-- 表を作り直すとトリガーも消えるので、027 と同じものを作り直す
CREATE TRIGGER IF NOT EXISTS requests_agent_ops_ins AFTER INSERT ON agent_ops WHEN NEW.status = 'pending' BEGIN
  INSERT OR IGNORE INTO requests (herdr_session, source, source_id, requester, op, target, detail, created_at)
  VALUES (NEW.herdr_session, 'agent_ops', NEW.id, NEW.requested_by, 'agent:' || NEW.op, NEW.target, NEW.args, NEW.created_at);
END;

-- 借用: 届け物・眠り・起こすの 3 つは、状態の確認から外への操作が終わるまでをこの中で行う。
-- 取るのは空いているか期限が切れているときだけ(条件つきの INSERT / UPDATE)。expires_at は ISO 8601(ミリ秒まで、UTC)
CREATE TABLE IF NOT EXISTS agent_leases (
  herdr_session TEXT NOT NULL,
  name          TEXT NOT NULL,
  holder        TEXT NOT NULL,
  purpose       TEXT NOT NULL,
  acquired_at   TEXT NOT NULL,
  expires_at    TEXT NOT NULL,
  PRIMARY KEY (herdr_session, name)
);
