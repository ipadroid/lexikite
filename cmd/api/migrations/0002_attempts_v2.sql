-- R13 迁移 0002：attempts 规范化表（双写期，老 user_records 不动、不切换读取）。
-- 适配说明：Go Attempt 无 cardRevision 字段，该列恒 NULL；rule_version/result 保留历史原值（含旧 0 版），不加 CHECK。
CREATE TABLE IF NOT EXISTS attempts_v2(
  owner_id TEXT NOT NULL,
  id TEXT NOT NULL,
  learner_id TEXT NOT NULL,
  card_id TEXT NOT NULL,
  mode TEXT NOT NULL,
  answer TEXT NOT NULL,
  hint INTEGER NOT NULL,
  revealed INTEGER NOT NULL,
  replays INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  result TEXT NOT NULL,
  rule_version INTEGER NOT NULL,
  card_revision INTEGER,
  created_at TEXT NOT NULL,
  created_ms INTEGER NOT NULL,
  PRIMARY KEY(owner_id,id),
  FOREIGN KEY(owner_id,learner_id) REFERENCES learners(user_id,id)
);
CREATE INDEX IF NOT EXISTS idx_attempts_v2_learner_time ON attempts_v2(owner_id,learner_id,created_ms DESC,id DESC);
CREATE INDEX IF NOT EXISTS idx_attempts_v2_pair ON attempts_v2(owner_id,learner_id,card_id,mode,created_ms,id);
