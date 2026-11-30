-- 031: チーム(ADR 0004 の段 3)。agent とチケットがどのチームのものかを持つ。チームの設定そのものは config 表の team:<名前>(tb team set)。
-- agents.team は tb agent open --team で書く(無ければ設定 team:<名前> の members で決まる)。
-- tasks.team はチケットを作ったときに、受付(intake)の条件に当たる最初のチーム(名前の順)。当たらなければ NULL。既存の行は NULL のまま。
ALTER TABLE agents ADD COLUMN team TEXT;
ALTER TABLE tasks ADD COLUMN team TEXT;
CREATE INDEX IF NOT EXISTS tasks_team ON tasks(herdr_session, team) WHERE team IS NOT NULL;
