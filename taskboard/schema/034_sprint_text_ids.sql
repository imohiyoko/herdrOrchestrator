-- 034: スプリントの ID を連番(S-1)から意味のある文字列(S-<project>-<期間>。例 S-ledger-2026W50)にする。
-- sprints.id を TEXT にし(<project>-<期間>。S- は出すときに付ける)、tasks.sprint_id と履歴(task_events の sprint)も写す。
-- 期間は ISO 週(開始日の週。YYYY"W"WW)。開始日が無い行は s<旧番号>。同じ session・同じ週が重なったら旧番号を足す。
CREATE TEMP TABLE _sprint_idmap (old INTEGER PRIMARY KEY, new TEXT NOT NULL);
INSERT INTO _sprint_idmap (old, new)
SELECT id,
       CASE WHEN rn > 1 THEN base || '-' || id ELSE base END
  FROM (SELECT id, base, row_number() OVER (PARTITION BY herdr_session, base ORDER BY id) AS rn
          FROM (SELECT id, herdr_session,
                       project || '-' ||
                       CASE WHEN start_date IS NULL THEN 's' || id
                            ELSE strftime('%Y', date(start_date, '-3 days', 'weekday 4')) || 'W' ||
                                 printf('%02d', (CAST(strftime('%j', date(start_date, '-3 days', 'weekday 4')) AS INTEGER) - 1) / 7 + 1)
                       END AS base
                  FROM sprints));

CREATE TABLE sprints_new (
  id            TEXT NOT NULL,                        -- <project>-<期間>(S-<id> として出す。session の中で一意)
  project       TEXT NOT NULL,
  name          TEXT NOT NULL,
  goal          TEXT,
  start_date    TEXT,                                -- YYYY-MM-DD(任意)
  end_date      TEXT,
  state         TEXT NOT NULL DEFAULT 'planned' CHECK (state IN ('planned','active','closed')),
  created_at    TEXT NOT NULL,
  started_at    TEXT,
  closed_at     TEXT,
  herdr_session TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (herdr_session, id)
);
INSERT INTO sprints_new (id, project, name, goal, start_date, end_date, state, created_at, started_at, closed_at, herdr_session)
SELECT m.new, s.project, s.name, s.goal, s.start_date, s.end_date, s.state, s.created_at, s.started_at, s.closed_at, s.herdr_session
  FROM sprints s JOIN _sprint_idmap m ON m.old = s.id;

UPDATE tasks SET sprint_id = (SELECT new FROM _sprint_idmap WHERE old = tasks.sprint_id) WHERE sprint_id IS NOT NULL;
UPDATE task_events SET old = 'S-' || (SELECT new FROM _sprint_idmap WHERE 'S-' || old = task_events.old) WHERE kind = 'sprint' AND old IN (SELECT 'S-' || old FROM _sprint_idmap);
UPDATE task_events SET new = 'S-' || (SELECT new FROM _sprint_idmap WHERE 'S-' || old = task_events.new) WHERE kind = 'sprint' AND new IN (SELECT 'S-' || old FROM _sprint_idmap);

DROP TABLE sprints;
ALTER TABLE sprints_new RENAME TO sprints;
CREATE UNIQUE INDEX sprints_one_active ON sprints(herdr_session, project) WHERE state='active';
DROP TABLE _sprint_idmap;
