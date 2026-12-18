-- R13 迁移 0003：attempts 表达式索引。执行前 Go 层以 json_valid 门控：
-- 存量 attempts body 存在非法 JSON 时整条迁移跳过（不删数据、不建索引），修复后重启补建。
CREATE INDEX IF NOT EXISTS idx_attempts_owner_learner_time
  ON user_records(owner,json_extract(body,'$.learnerId'),json_extract(body,'$.createdAt'),id)
  WHERE kind='attempts';
