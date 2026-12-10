-- 035: スプリントを「流れ」(例 review / other)ごとに持てるようにする。
-- active は (session, project, flow) で 1 つ。既存のスプリントは flow='other'(ID は変えない)。
ALTER TABLE sprints ADD COLUMN flow TEXT NOT NULL DEFAULT 'other';
DROP INDEX IF EXISTS sprints_one_active;
CREATE UNIQUE INDEX sprints_one_active ON sprints(herdr_session, project, flow) WHERE state='active';
