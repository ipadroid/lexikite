import { useMemo, useState } from "react";
import { accountID, learnerID } from "./db";
import { readKeySound, setKeySound, type KeySound } from "./keySounds";
import {
  readShowTranslation,
  writeShowTranslation,
} from "./features/study/translationPreference";
import { SpeedSwitch } from "./SpeedSwitch";
import { ThemeMenu } from "./ThemePicker";
import { summarizeStudentProgress } from "./studentProgressModel";
import type { Attempt, Speed } from "./types";
import "./student-progress.css";

/**
 * 学生「我的」（R09）：当前档案进度聚合（复用统一口径，见 studentProgressModel）、
 * 学习偏好（语速/击键音效/显示翻译/主题）与家长入口、安全退出。
 * 安全边界：本视图不渲染 AccountSettings 的任何账号管理动作
 * （改密码、改邮箱/手机号、备份导入导出），不显示其他档案的数据；
 * 唯一的账号级动作是经两步确认退出整个家庭账号（onLogout 由 App 既有逻辑执行）。
 * 家长入口只触发 onParent 打开既有密码解锁弹窗，不存在绕过校验的路径。
 */
export function StudentProgressView({
  learnerName,
  learnerId,
  attempts,
  speed,
  onSpeedChange,
  onParent,
  onLogout,
  onGoPractice,
  onRetry,
}: {
  learnerName?: string;
  learnerId: string;
  /** null/undefined = 记录尚在加载或加载失败（attemptSnapshot 未就绪），不按零展示。 */
  attempts: Attempt[] | null | undefined;
  speed: Speed;
  onSpeedChange: (speed: Speed) => void;
  onParent: () => void;
  onLogout: () => void;
  onGoPractice: () => void;
  onRetry?: () => void;
}) {
  const now = useMemo(() => new Date(), []);
  const summary = useMemo(
    () => (attempts ? summarizeStudentProgress(attempts, learnerId, now) : undefined),
    [attempts, learnerId, now],
  );
  const [sound, setSound] = useState<KeySound>(() => readKeySound());
  const [showTranslation, setShowTranslation] = useState(() =>
    readShowTranslation(accountID(), learnerID()),
  );
  const [confirmLogout, setConfirmLogout] = useState(false);

  const changeKeySound = (next: KeySound) => {
    setKeySound(next);
    setSound(next);
  };
  const changeShowTranslation = (next: boolean) => {
    writeShowTranslation(accountID(), learnerID(), next);
    setShowTranslation(next);
  };

  return (
    <div className="student-profile">
      <section className="panel student-profile-section" aria-labelledby="student-profile-title">
        <div className="student-profile-head">
          <h2 id="student-profile-title">{learnerName ? `${learnerName} 的进步` : "我的进步"}</h2>
        </div>
        {!summary ? (
          <div role="status">
            <p className="muted">正在整理你的学习记录…</p>
            {onRetry && (
              <button type="button" onClick={onRetry}>
                重新整理
              </button>
            )}
          </div>
        ) : !summary.hasData ? (
          <p className="muted" role="status">
            还没有学习记录。去学几个新词，记录会出现在这里。
          </p>
        ) : (
          <>
            <div className="student-profile-stats" aria-label="学习进度">
              <div className="student-profile-stat">
                <b>{summary.todayCount}</b>
                <span>今天完成的题数</span>
              </div>
              <div className="student-profile-stat">
                <b>{summary.practicedCardCount}</b>
                <span>累计练过的单词</span>
              </div>
              <div className="student-profile-stat">
                <b>{summary.needsPracticeCardCount}</b>
                <span>还想多练几遍的词</span>
              </div>
              <div className="student-profile-stat">
                <b>{summary.last7DaysAttempts}</b>
                <span>最近 7 天完成的题数</span>
              </div>
              <div className="student-profile-stat">
                <b>
                  {summary.independentAccuracy === null
                    ? "还没判定"
                    : `${summary.independentAccuracy}%`}
                </b>
                <span>独立答对的比例（已判定 {summary.metrics.assessed} 题）</span>
              </div>
              <div className="student-profile-stat">
                <b>{summary.metrics.assisted}</b>
                <span>用提示答对的题数</span>
              </div>
            </div>
            {summary.needsPracticeCardCount > 0 && (
              <div className="student-profile-actions">
                <button type="button" className="primary" onClick={onGoPractice}>
                  去练习再练一练 →
                </button>
              </div>
            )}
          </>
        )}
      </section>

      <section className="panel student-profile-section" aria-labelledby="student-profile-prefs">
        <h3 id="student-profile-prefs">学习偏好</h3>
        <div className="student-profile-pref-row">
          <span>播放速度</span>
          <SpeedSwitch speed={speed} onChange={onSpeedChange} />
        </div>
        <div className="student-profile-pref-row">
          <span>击键音效</span>
          <select
            aria-label="击键音效"
            value={sound}
            onChange={(event) => changeKeySound(event.currentTarget.value as KeySound)}
          >
            <option value="off">静音</option>
            <option value="blue">青轴</option>
            <option value="brown">茶轴</option>
          </select>
        </div>
        <div className="student-profile-pref-row">
          <span>句子显示中文翻译</span>
          <button
            type="button"
            role="switch"
            aria-checked={showTranslation}
            aria-label="句子显示中文翻译"
            onClick={() => changeShowTranslation(!showTranslation)}
          >
            {showTranslation ? "已开启" : "已关闭"}
          </button>
        </div>
        <div className="student-profile-pref-row">
          <span>界面主题</span>
          <ThemeMenu />
        </div>
      </section>

      <section className="panel student-profile-section" aria-labelledby="student-profile-account">
        <h3 id="student-profile-account">家长与退出</h3>
        <div className="student-profile-actions">
          <button type="button" className="primary" onClick={onParent}>
            家长入口
          </button>
          {!confirmLogout && (
            <button type="button" onClick={() => setConfirmLogout(true)}>
              安全退出
            </button>
          )}
        </div>
        {confirmLogout && (
          <div className="student-profile-logout-confirm" role="alert">
            <p>确定要退出整个家庭账号吗？退出后需要重新登录，本地已保存的学习记录不会丢失。</p>
            <div className="student-profile-actions">
              <button type="button" className="primary" onClick={onLogout}>
                确认退出
              </button>
              <button type="button" onClick={() => setConfirmLogout(false)}>
                先不退出
              </button>
            </div>
          </div>
        )}
      </section>
    </div>
  );
}
