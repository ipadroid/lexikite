-- R13 第二步迁移 0004：复习状态投影表（按 scheduler_version 分行）。
-- 字段与规格 13.2 一致，另加 reason 以便投影重建的状态与重放 Evaluate 的 DetailNote 一致。
-- 幂等：CREATE TABLE/INDEX IF NOT EXISTS，存量库重启不重复建（schema_migrations 登记防重跑）。
CREATE TABLE IF NOT EXISTS card_review_states(
  owner_id TEXT NOT NULL,
  learner_id TEXT NOT NULL,
  card_id TEXT NOT NULL,
  mode TEXT NOT NULL,
  scheduler_version TEXT NOT NULL,
  stage INTEGER NOT NULL,
  attempts_count INTEGER NOT NULL,
  last_result TEXT NOT NULL,
  last_attempt_at TEXT NOT NULL,
  last_attempt_id TEXT NOT NULL,
  qualified_at TEXT NOT NULL,
  due_date TEXT NOT NULL,
  retry_at TEXT NOT NULL,
  needs_retry INTEGER NOT NULL,
  needs_review INTEGER NOT NULL,
  timezone TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(owner_id,learner_id,card_id,mode,scheduler_version),
  FOREIGN KEY(owner_id,learner_id) REFERENCES learners(user_id,id)
);
CREATE INDEX IF NOT EXISTS idx_review_due ON card_review_states(owner_id,learner_id,scheduler_version,due_date);
