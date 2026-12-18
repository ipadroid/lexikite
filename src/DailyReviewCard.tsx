import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeft,
  CheckCircle2,
  ChevronDown,
  Clock,
  Flame,
  Play,
  RefreshCw,
  RotateCcw,
  Sparkles,
} from "lucide-react";
import { prepareKeySound, type KeySound } from "./keySounds";
import { player } from "./player";
import { playRecording } from "./playRecording";
import { PracticeQuestion } from "./PracticeQuestion";
import {
  classicFeedback,
  classicPrompt,
  type QuestionAnswer,
  type QuestionPrompt,
} from "./practiceQuestionModel";
import { saveAttempt, sync } from "./repository";
import { fetchDailyReviewToday } from "./reviewApi";
import { retryAfterStaleScope } from "./staleScopeRetry";
import { currentGradingRuleVersion, gradeV2, modeNames } from "./study";
import type {
  Card,
  Mode,
  ReviewOutcome,
  ReviewShortTermRetry,
  ReviewTodayItem,
  ReviewTodayResponse,
  Speed,
} from "./types";
import "./daily-review.css";

type QueueEntry = {
  card: Card;
  mode: Mode;
  collectionName: string;
  reason: string;
};

type ReviewSession = {
  id: string;
  isRetry: boolean;
  queue: QueueEntry[];
  index: number;
  question: QuestionPrompt;
  autoplay?: Promise<boolean>;
};

const OUTCOME_LABELS: Record<ReviewOutcome, string> = {
  pending: "待复习",
  retained: "稳固保持",
  improved: "攻克进步",
  needs_support: "仍需巩固",
};

const LAST_RESULT_LABELS: Record<string, string> = {
  incorrect: "上次答错",
  assisted: "上次用了提示",
  revealed: "上次查看了答案",
  different: "上次表达不同",
};

function formatClockTime(iso: string) {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return "";
  return new Intl.DateTimeFormat("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
  }).format(ts);
}

function retryReasonText(retry: ReviewShortTermRetry) {
  const label = LAST_RESULT_LABELS[retry.lastResult] ?? "刚才需巩固";
  return `${label} · 趁热再试一次`;
}

/**
 * 学生「任务」页顶部的「今日复习」闭环卡片与混排连刷播放器。
 */
export function DailyReviewCard({
  activeLearnerId,
  activeLearnerName,
  speed,
  sound,
  refreshKey,
  favoriteIds,
  onToggleFavorite,
  onSaved,
  onError,
  onSessionChange,
  onLearnNew,
}: {
  activeLearnerId: string;
  activeLearnerName?: string;
  speed: Speed;
  sound: KeySound;
  refreshKey: number;
  // 当前档案收藏（题卡星形用）；未传时不渲染。
  favoriteIds?: ReadonlySet<string>;
  onToggleFavorite?: (cardId: string) => void;
  onSaved: () => Promise<void>;
  onError: (message: string) => void;
  onSessionChange?: (active: boolean) => void;
  // R07：今日无到期题时引导学新词（不改写当日冻结复习计划）。
  onLearnNew?: () => void;
}) {
  const [data, setData] = useState<ReviewTodayResponse>();
  const [loading, setLoading] = useState(true);
  const [syncingResult, setSyncingResult] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [session, setSession] = useState<ReviewSession>();
  const [nowMs, setNowMs] = useState(Date.now);
  const answeredInSessionRef = useRef(false);
  const sessionChangeRef = useRef(onSessionChange);
  sessionChangeRef.current = onSessionChange;

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  const loadToday = useCallback(async () => {
    setLoading(true);
    setLoadError("");
    try {
      // 冷启动时序兜底：挂载瞬间作用域再切换会让本次请求以 StaleScopeError 被拒，
      // 组件仍挂载时自动以新作用域重拉（见 staleScopeRetry），不向用户报「学习档案已切换」。
      const response = await retryAfterStaleScope(
        () => fetchDailyReviewToday(activeLearnerId),
        () => !mountedRef.current,
      );
      setData(response);
      setNowMs(Date.now());
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [activeLearnerId]);

  useEffect(() => {
    void loadToday();
  }, [loadToday, refreshKey]);

  // 切换学习档案时自动退出当前连刷会话
  useEffect(() => {
    player.stop();
    answeredInSessionRef.current = false;
    setSession(undefined);
    sessionChangeRef.current?.(false);
  }, [activeLearnerId]);

  // 存在未满 10 分钟的短时纠错条目时，定时刷新倒计时提示
  useEffect(() => {
    const retries = data?.shortTermRetries ?? [];
    if (session || retries.length === 0 || retries.every((item) => item.isReady)) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), 30000);
    return () => window.clearInterval(timer);
  }, [data, session]);

  useEffect(() => () => player.stop(), []);

  const remainingPlayable = useMemo<QueueEntry[]>(() => {
    if (!data) return [];
    return data.items
      .filter((item): item is ReviewTodayItem & { card: Card } =>
        Boolean(!item.completed && !item.unavailable && item.card),
      )
      .map((item) => ({
        card: item.card,
        mode: item.mode,
        collectionName: item.collectionName || "未分组",
        reason: item.reason || "记忆曲线到期复测",
      }));
  }, [data]);

  const remainingModeCounts = useMemo(() => {
    const counts = new Map<Mode, number>();
    for (const item of remainingPlayable) {
      counts.set(item.mode, (counts.get(item.mode) ?? 0) + 1);
    }
    return Array.from(counts.entries());
  }, [remainingPlayable]);

  const openQuestion = useCallback(
    (queue: QueueEntry[], index: number, isRetry: boolean, sessionId: string) => {
      player.stop();
      const target = queue[index];
      if (!target) return;
      if (target.mode !== "order" && target.mode !== "word-order") {
        prepareKeySound(sound);
      }
      const question = classicPrompt(target.card, target.mode);
      const autoplay =
        question.mode === "dictation" && question.audioText
          ? playRecording(question.audioText, speed, "practice")
          : undefined;
      setSession({
        id: sessionId,
        isRetry,
        queue,
        index,
        question,
        autoplay,
      });
    },
    [sound, speed],
  );

  const startQueue = (queue: QueueEntry[], isRetry: boolean) => {
    if (queue.length === 0) return;
    answeredInSessionRef.current = false;
    sessionChangeRef.current?.(true);
    openQuestion(queue, 0, isRetry, crypto.randomUUID());
  };

  const exitSession = async (syncAndReload: boolean) => {
    player.stop();
    setSession(undefined);
    sessionChangeRef.current?.(false);
    if (syncAndReload || answeredInSessionRef.current) {
      answeredInSessionRef.current = false;
      setSyncingResult(true);
      try {
        await sync().catch(() => {});
        await loadToday();
      } finally {
        setSyncingResult(false);
      }
    }
  };

  // 专注答题视图（与任务列表及作业作答互斥）
  if (session) {
    const current = session.queue[session.index];
    const progressPct = Math.round(
      ((session.index + 1) / Math.max(1, session.queue.length)) * 100,
    );

    return (
      <section className="daily-review-player" aria-label={session.isRetry ? "短时纠错练习" : "今日复习练习"}>
        <div className="panel daily-review-player-head">
          <div className="daily-review-player-meta">
            <div className="daily-review-player-title-row">
              <h2>{session.isRetry ? "短时趁热纠错" : "今日复习"}</h2>
              <span className="daily-review-context-pill">
                {current.collectionName} · {modeNames[current.mode]} · {current.reason}
              </span>
            </div>
            <div className="daily-review-player-progress">
              <div className="daily-review-progress-bar" aria-hidden="true">
                <span style={{ width: `${progressPct}%` }} />
              </div>
              <small>
                第 {session.index + 1} / {session.queue.length} 题
              </small>
            </div>
          </div>
          <button
            type="button"
            className="daily-review-back-btn"
            onClick={() => void exitSession(false)}
          >
            <ArrowLeft size={15} aria-hidden="true" />
            返回任务页
          </button>
        </div>

        <PracticeQuestion
          key={`${session.id}:${session.index}:${current.card.id}:${current.mode}`}
          question={session.question}
          number={session.index + 1}
          total={session.queue.length}
          speed={speed}
          sound={sound}
          autoplay={session.autoplay}
          finishLabel={session.isRetry ? "完成纠错" : "查看今日结算"}
          favorite={onToggleFavorite && session.question.cardId ? { favorited: !!favoriteIds?.has(session.question.cardId), word: current.card.word, onToggle: onToggleFavorite } : undefined}
          onError={onError}
          onSubmit={async (answer: QuestionAnswer) => {
            const result = gradeV2(
              current.card,
              answer.answer,
              answer.hint,
              answer.revealed,
              current.mode,
            );
            await saveAttempt({
              ...answer,
              id: crypto.randomUUID(),
              cardId: current.card.id,
              learnerId: activeLearnerId || undefined,
              mode: current.mode,
              createdAt: new Date().toISOString(),
              result,
              ruleVersion: currentGradingRuleVersion,
            });
            answeredInSessionRef.current = true;
            void onSaved().catch((err) => onError(String(err)));
            return classicFeedback(current.card, current.mode, result);
          }}
          onNext={() => {
            const nextIndex = session.index + 1;
            if (nextIndex < session.queue.length) {
              openQuestion(session.queue, nextIndex, session.isRetry, session.id);
            } else {
              void exitSession(true);
            }
          }}
        />
      </section>
    );
  }

  if (loading && !data) {
    return (
      <section className="panel daily-review-card is-loading" aria-busy="true">
        <div className="daily-review-head">
          <div className="daily-review-title-group">
            <span className="daily-review-eyebrow">
              <Sparkles size={14} aria-hidden="true" /> 记忆曲线复测
            </span>
            <h2>今日复习</h2>
          </div>
        </div>
        <p className="muted" role="status">正在为你准备今日复习计划…</p>
      </section>
    );
  }

  if (!data && loadError) {
    return (
      <section className="panel daily-review-card is-error">
        <div className="daily-review-head">
          <div className="daily-review-title-group">
            <span className="daily-review-eyebrow">
              <Sparkles size={14} aria-hidden="true" /> 记忆曲线复测
            </span>
            <h2>今日复习</h2>
          </div>
          <button type="button" onClick={() => void loadToday()}>
            <RefreshCw size={14} aria-hidden="true" /> 重试
          </button>
        </div>
        <p className="muted">暂时无法获取今日复习计划：{loadError}</p>
      </section>
    );
  }

  if (!data) return null;

  const { summary, items, shortTermRetries } = data;
  const progressPct =
    summary.total > 0 ? Math.round((summary.completed / summary.total) * 100) : 100;

  return (
    <section
      id="daily-review-card"
      className={`panel daily-review-card${
        summary.total === 0
          ? " is-empty"
          : summary.allCompleted
            ? " is-completed"
            : " is-pending"
      }`}
      aria-labelledby="daily-review-title"
    >
      <div className="daily-review-head">
        <div className="daily-review-title-group">
          <div className="daily-review-eyebrow-row">
            <span className="daily-review-eyebrow">
              <Sparkles size={14} aria-hidden="true" /> 记忆曲线复测
            </span>
            {activeLearnerName && (
              <span className="daily-review-learner-tag">{activeLearnerName}</span>
            )}
            <span className="daily-review-date-tag">{data.planDate}</span>
          </div>

          {summary.total > 0 && !summary.allCompleted ? (
            <h2 id="daily-review-title">
              今日复习 · 还剩 {summary.remaining} / {summary.total} 题
            </h2>
          ) : summary.total > 0 && summary.allCompleted ? (
            <h2 id="daily-review-title" className="is-done">
              <CheckCircle2 size={20} aria-hidden="true" />
              今日复习已完成
            </h2>
          ) : (
            <h2 id="daily-review-title" className="is-done">
              <CheckCircle2 size={20} aria-hidden="true" />
              今日复习
            </h2>
          )}
        </div>

        <div className="daily-review-head-actions">
          {summary.total > 0 && !summary.allCompleted && (
            <button
              type="button"
              className="primary daily-review-start-btn"
              disabled={syncingResult || remainingPlayable.length === 0}
              onClick={() => startQueue(remainingPlayable, false)}
            >
              <Play size={15} aria-hidden="true" />
              {summary.completed > 0 ? "继续复习" : "开始今日复习"}
            </button>
          )}
          <button
            type="button"
            className="daily-review-refresh-btn"
            disabled={loading || syncingResult}
            aria-label="刷新今日复习"
            title="刷新今日复习"
            onClick={() => void loadToday()}
          >
            <RefreshCw
              size={15}
              className={loading || syncingResult ? "spin" : undefined}
              aria-hidden="true"
            />
          </button>
        </div>
      </div>

      {syncingResult && (
        <p className="daily-review-syncing" role="status">
          正在更新今日复习结算…
        </p>
      )}

      {/* 状态一：有待复习题 */}
      {summary.total > 0 && !summary.allCompleted && (
        <div className="daily-review-pending-body">
          <div className="daily-review-progress-wrap">
            <div className="daily-review-progress-bar" aria-hidden="true">
              <span style={{ width: `${progressPct}%` }} />
            </div>
            <span className="daily-review-progress-text">
              已完成 {summary.completed}/{summary.total} 题
            </span>
          </div>

          <div className="daily-review-preview-row">
            {summary.completedViaAssignment > 0 && (
              <span className="daily-review-assignment-note">
                其中 {summary.completedViaAssignment} 题已在家庭作业中完成
              </span>
            )}
            <div className="daily-review-mode-chips" aria-label="待复习题型分布">
              {remainingModeCounts.map(([mode, count]) => (
                <span key={mode} className="daily-review-mode-chip">
                  {modeNames[mode]} {count} 题
                </span>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* 状态二：全部完成，展示统一结算摘要与可展开明细 */}
      {summary.total > 0 && summary.allCompleted && (
        <div className="daily-review-done-body">
          <p className="daily-review-headline">{summary.headline}</p>
          <div className="daily-review-summary-badges">
            <div className="daily-review-stat is-retained">
              <strong>{summary.retained}</strong>
              <span>稳固保持</span>
            </div>
            <div className="daily-review-stat is-improved">
              <strong>{summary.improved}</strong>
              <span>攻克进步</span>
            </div>
            <div className="daily-review-stat is-support">
              <strong>{summary.needsSupport}</strong>
              <span>
                仍需巩固
                {summary.needsSupportRetriedCorrect > 0 &&
                  `（${summary.needsSupportRetriedCorrect} 题重试已答对）`}
              </span>
            </div>
          </div>

          {summary.completedViaAssignment > 0 && (
            <p className="daily-review-assignment-note">
              其中 {summary.completedViaAssignment} 题已在家庭作业中自动计入今日复习。
            </p>
          )}

          <details className="daily-review-details">
            <summary>
              <span>查看今日每题结果（{items.length} 题）</span>
              <ChevronDown size={16} aria-hidden="true" />
            </summary>
            <ul className="daily-review-item-list" role="list">
              {items.map((item) => (
                <li key={`${item.cardId}:${item.mode}`} className="daily-review-item-row">
                  <div className="daily-review-item-main">
                    <div className="daily-review-item-word">
                      <strong>{item.card?.word ?? "卡片已不可用"}</strong>
                      {item.card?.meaning && (
                        <span className="daily-review-item-meaning">{item.card.meaning}</span>
                      )}
                    </div>
                    <div className="daily-review-item-tags">
                      <span className="daily-review-tag">{item.collectionName || "未分组"}</span>
                      <span className="daily-review-tag">{modeNames[item.mode]}</span>
                      <span className={`daily-review-outcome is-${item.outcome}`}>
                        {item.unavailable ? "已移除" : OUTCOME_LABELS[item.outcome]}
                      </span>
                      {item.retriedCorrect && (
                        <span className="daily-review-tag is-retried">重试已答对</span>
                      )}
                      {item.source === "assignment" && (
                        <span className="daily-review-tag is-assignment">家庭作业已完成</span>
                      )}
                    </div>
                  </div>
                  <div className="daily-review-item-next">
                    {item.unavailable ? (
                      <span>该卡片当前已不可用</span>
                    ) : !item.stageAdvanced && item.firstResult === "correct" ? (
                      <span className="is-stage-hold">
                        间隔不足 20 小时，保持当前阶段（阶段 {item.stage}）·{" "}
                        {item.nextReviewLabel}
                      </span>
                    ) : (
                      <span>
                        阶段 {item.stage} · {item.nextReviewLabel}
                        {item.nextDueDate ? `（${item.nextDueDate}）` : ""}
                      </span>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          </details>
        </div>
      )}

      {/* 状态三：今天无到期题 */}
      {summary.total === 0 && (
        <div className="daily-review-empty-body">
          <p className="daily-review-empty-title">
            今天的复习完成了，当前没有到期的旧题
          </p>
          <p className="daily-review-empty-sub">
            不会硬塞新词进来；之前练过的词会在间隔到期后自动出现在这里。
          </p>
          {onLearnNew && (
            <button type="button" className="primary daily-review-learn-new-btn" onClick={onLearnNew}>
              去学几个新词 →
            </button>
          )}
        </div>
      )}

      {/* 独立短时纠错轻入口：自愿点击，不影响上方今日复习完成状态 */}
      {shortTermRetries.length > 0 && (
        <div className="daily-review-retries" aria-label="短时纠错入口">
          <div className="daily-review-retries-head">
            <div className="daily-review-retries-title">
              <Flame size={15} aria-hidden="true" />
              <span>
                刚才有 <strong>{shortTermRetries.length}</strong> 题用了提示或答错，想趁热再试一次吗？
              </span>
            </div>
            {shortTermRetries.length > 1 && (
              <button
                type="button"
                className="daily-review-retry-all-btn"
                onClick={() =>
                  startQueue(
                    shortTermRetries.map((retry) => ({
                      card: retry.card,
                      mode: retry.mode,
                      collectionName: retry.collectionName || "未分组",
                      reason: retryReasonText(retry),
                    })),
                    true,
                  )
                }
              >
                <RotateCcw size={13} aria-hidden="true" />
                全部再试（{shortTermRetries.length} 题）
              </button>
            )}
          </div>
          <ul className="daily-review-retry-list" role="list">
            {shortTermRetries.map((retry) => {
              const readyTs = Date.parse(retry.readyAt);
              const isReadyNow = retry.isReady || (Number.isFinite(readyTs) && readyTs <= nowMs);
              const minsLeft = Number.isFinite(readyTs)
                ? Math.max(1, Math.ceil((readyTs - nowMs) / 60000))
                : 10;
              return (
                <li key={`${retry.card.id}:${retry.mode}`} className="daily-review-retry-item">
                  <div className="daily-review-retry-info">
                    <strong>{retry.card.word}</strong>
                    <span className="daily-review-tag">{modeNames[retry.mode]}</span>
                    <span className="daily-review-tag">
                      {LAST_RESULT_LABELS[retry.lastResult] ?? "刚才未独立答对"}
                    </span>
                    <span className={`daily-review-retry-wait${isReadyNow ? " is-ready" : ""}`}>
                      <Clock size={12} aria-hidden="true" />
                      {isReadyNow
                        ? "已满 10 分钟"
                        : `建议 ${minsLeft} 分钟后再试（${formatClockTime(retry.readyAt)}）`}
                    </span>
                  </div>
                  <button
                    type="button"
                    className={`daily-review-retry-btn${isReadyNow ? " is-ready" : ""}`}
                    onClick={() =>
                      startQueue(
                        [
                          {
                            card: retry.card,
                            mode: retry.mode,
                            collectionName: retry.collectionName || "未分组",
                            reason: retryReasonText(retry),
                          },
                        ],
                        true,
                      )
                    }
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    {isReadyNow ? "再试一次" : "提前再试"}
                  </button>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </section>
  );
}
