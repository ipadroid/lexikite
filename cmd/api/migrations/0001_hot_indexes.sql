-- R13 首批迁移 0001：热路径索引（列名已按真实基线 schema 核对）。
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires ON admin_sessions(expires);
CREATE INDEX IF NOT EXISTS idx_practice_runs_retry_learner ON practice_runs(retry_of,learner_id);
CREATE INDEX IF NOT EXISTS idx_practice_papers_author ON practice_papers(author_id);
-- learners.id 已是全局主键；该复合唯一索引是 attempts_v2 复合外键的父键要求。
CREATE UNIQUE INDEX IF NOT EXISTS idx_learners_owner_id ON learners(user_id,id);
