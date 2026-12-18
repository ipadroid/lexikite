-- R12 转码状态机迁移 0005：media_transcodes 增加失败计数、最近错误与下次到期时间。
-- 既有 state（pending/retired）与 due 列保留：新状态 permanent_failed 只经新列状态机写入；
-- next_due 为调度权威时间，写入时与 due 同步（due 保留兼容既有索引与 retired grace 语义），
-- 存量行按 due 回填 next_due。基线 CREATE TABLE（auth.go）不预置新列，否则本迁移在新库上重复加列失败。
ALTER TABLE media_transcodes ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE media_transcodes ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
ALTER TABLE media_transcodes ADD COLUMN next_due INTEGER NOT NULL DEFAULT 0;
UPDATE media_transcodes SET next_due=due WHERE next_due=0 AND due<>0;
CREATE INDEX IF NOT EXISTS media_transcodes_next_due ON media_transcodes(next_due);
