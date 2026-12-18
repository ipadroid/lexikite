import type { TodayAction } from "./studentTodayModel";
import "../../student-today.css";

/**
 * 学生今日摘要视图（接入现有“任务”页导航框架，R09 双 Shell 之前不新增页面路由）。
 * 数据未就绪（loading）或加载失败（loadFailed）时只显示加载/重试，不把未知当作零。
 */
export function StudentToday({
  learnerName,
  loading,
  loadFailed = false,
  primary,
  pendingAssignments = 0,
  dueReview = 0,
  newWords = 0,
  newWordLimit = 5,
  resumeStudyLabel,
  todayDoneCount,
  onRetry,
  onResumeExam,
  onResumeStudy,
  onAssignment,
  onReview,
  onNewWords,
}: {
  learnerName?: string;
  loading: boolean;
  loadFailed?: boolean;
  primary?: TodayAction;
  pendingAssignments?: number;
  dueReview?: number;
  newWords?: number;
  /** 每日新词个数上限（家长按档案设置，未配置默认 5）；按钮展示 min(上限, 可学新词数)。 */
  newWordLimit?: number;
  resumeStudyLabel?: string;
  todayDoneCount: number;
  onRetry?: () => void;
  onResumeExam: () => void;
  onResumeStudy: () => void;
  onAssignment: () => void;
  onReview: () => void;
  onNewWords: () => void;
}) {
  return (
    <section className="student-today panel" aria-labelledby="student-today-title">
      <div className="student-today-head">
        <h2 id="student-today-title">今天也学一点英语！</h2>
        {learnerName && <span className="student-today-learner">{learnerName} · 当前档案</span>}
      </div>

      {loading && !loadFailed ? (
        <p className="muted" role="status" aria-busy="true">正在为你准备今天的学习安排…</p>
      ) : loadFailed ? (
        <div className="student-today-failed">
          <p className="muted" role="alert">暂时无法获取今天的安排，本地已学内容不受影响。</p>
          {onRetry && <button type="button" onClick={onRetry}>重试获取</button>}
        </div>
      ) : primary === "resume-exam" ? (
        <div className="student-today-cta">
          <div>
            <h3>测验进行中</h3>
            <p className="muted">先把正在做的测验做完，完成后会自动解锁其他页面。</p>
          </div>
          <button type="button" className="primary" onClick={onResumeExam}>继续作答 →</button>
        </div>
      ) : primary === "resume-study" ? (
        <div className="student-today-cta">
          <div>
            <h3>继续上次学习</h3>
            {resumeStudyLabel && <p className="muted">{resumeStudyLabel}</p>}
          </div>
          <button type="button" className="primary" onClick={onResumeStudy}>继续学习 →</button>
        </div>
      ) : primary === "assignment" ? (
        <div className="student-today-cta">
          <div>
            <h3>家庭任务待完成</h3>
            <p className="muted">还有 {pendingAssignments} 项家庭任务没有完成。</p>
          </div>
          <button type="button" className="primary" onClick={onAssignment}>去做任务 →</button>
        </div>
      ) : primary === "review" ? (
        <div className="student-today-cta">
          <div>
            <h3>今日复习</h3>
            <p className="muted">今天有 {dueReview} 个词到期需要复习。</p>
          </div>
          <button type="button" className="primary" onClick={onReview}>开始复习 →</button>
        </div>
      ) : primary === "new-words" ? (
        <div className="student-today-cta">
          <div>
            <h3>先学几个新词</h3>
            <p className="muted">还没有到期复习，先认一认新词吧。</p>
          </div>
          <button type="button" className="primary" onClick={onNewWords}>学习新词（{Math.min(newWordLimit, newWords)} 个）→</button>
        </div>
      ) : primary === "done" ? (
        <div className="student-today-cta">
          <div>
            <h3>今天的先学完啦</h3>
            <p className="muted">今日复习已完成，也可以再学几个新词。</p>
          </div>
          {newWords > 0 && (
            <button type="button" onClick={onNewWords}>再学新词 →</button>
          )}
        </div>
      ) : primary === "no-content" ? (
        <div className="student-today-cta">
          <div>
            <h3>还没有学习内容</h3>
            <p className="muted">请家长添加教材后，再来学习新词。</p>
          </div>
        </div>
      ) : null}

      {!loading && !loadFailed && (
        <div className="student-today-stats" aria-label="今日概览">
          <span>今日复习 {dueReview} 词</span>
          <span>学习新词 {newWords} 词</span>
          <span>家庭任务 {pendingAssignments} 项待完成</span>
          <span>今日成长：已完成 {todayDoneCount} 道题</span>
        </div>
      )}
    </section>
  );
}
