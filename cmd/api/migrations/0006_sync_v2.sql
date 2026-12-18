-- R13 第三步迁移 0006：增量同步 v2 三表。
-- record_versions：每记录独立版本（从 1 起），deleted 标记 tombstone。
-- sync_changes：全局单调 seq（AUTOINCREMENT 允许间隙）、按 owner 过滤；attempts 带 learner_id。
-- sync_receipts：mutationId + digest + 结果回执，支持幂等重放（异 digest 拒绝）。
-- 本步只建表与索引，不删除行、不清理日志；过期 cursor 由端点以 410 RESET_REQUIRED 判定。
CREATE TABLE IF NOT EXISTS record_versions(
  owner TEXT NOT NULL,
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  version INTEGER NOT NULL,
  deleted INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(owner,kind,id)
);
CREATE TABLE IF NOT EXISTS sync_changes(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  owner TEXT NOT NULL,
  kind TEXT NOT NULL,
  id TEXT NOT NULL,
  learner_id TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL,
  op TEXT NOT NULL CHECK(op IN ('upsert','delete')),
  body TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS sync_changes_owner_seq ON sync_changes(owner,seq);
CREATE INDEX IF NOT EXISTS sync_changes_owner_learner_seq ON sync_changes(owner,learner_id,seq);
CREATE TABLE IF NOT EXISTS sync_receipts(
  owner TEXT NOT NULL,
  mutation_id TEXT NOT NULL,
  digest TEXT NOT NULL,
  result TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY(owner,mutation_id)
);
