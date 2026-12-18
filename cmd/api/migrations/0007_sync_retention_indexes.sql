-- 小尾巴二迁移 0007：同步日志保留清理的 created_at 索引。
-- sync_changes/sync_receipts 已有 created_at 列（0006），本迁移仅补索引，
-- 支撑启动批量清理（created_at < cutoff）与 changes 保留下界判定（owner + created_at）。
-- record_versions 不删，不建其清理索引。
CREATE INDEX IF NOT EXISTS sync_changes_created_at ON sync_changes(created_at);
CREATE INDEX IF NOT EXISTS sync_changes_owner_created_seq ON sync_changes(owner,created_at,seq);
CREATE INDEX IF NOT EXISTS sync_receipts_created_at ON sync_receipts(created_at);
