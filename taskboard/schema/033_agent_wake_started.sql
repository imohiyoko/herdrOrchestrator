-- ADR 0010 の段 B: 起こす速さの上限(limits の wake_min_interval_sec)に使う、最後に起こし始めた時刻。
-- 枠の確保(sleeping → waking)で書く。起こし終えても消さない(次の確保がこれとの間隔を見る)。
ALTER TABLE agents ADD COLUMN wake_started_at TEXT;
