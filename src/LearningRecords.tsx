import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookOpen,
  Calendar,
  CheckCircle2,
  ChevronDown,
  ClipboardList,
  Flame,
  History,
  Layers,
  RotateCcw,
  Search,
  Sparkles,
  UserRound,
} from "lucide-react";
import { api, post } from "./db";
import { createAssignmentCreateRequestTracker } from "./assignmentCreateRequest";
import { ModalDialog } from "./ModalDialog";
import { UnitScopePicker } from "./UnitScopePicker";
import {
  buildRecordsAssignment,
  type RecordsAssignmentPair,
  type RecordsAssignmentSource,
} from "./recordsAssignment";
import { sortCardsByEnglish } from "./collections";
import {
  filterHistory,
  groupHistoryByDay,
  learningMetricsFromAttempts,
  paginateRecords,
  prepareHistory,
  summarizeHistory,
  summarizeWeek,
  type DatedAttempt,
  type HistoryFilters,
} from "./learning-records-model";
import { classicFeedback, resultLabels } from "./practiceQuestionModel";
import { fetchDailyReviewToday, fetchReviewProgress } from "./reviewApi";
import {
  buildCardProgressEntries,
  indexProgress,
  indexReviewProgress,
  modeNames,
} from "./study";
import type {
  Assignment,
  Attempt,
  Card,
  Collection,
  Mode,
  Result,
  ReviewModeProgress,
  ReviewOutcome,
  ReviewProgressResponse,
  ReviewTodayResponse,
} from "./types";
import "./learning-records.css";

const modes = Object.keys(modeNames) as Mode[];
const shortResults: Record<Result, string> = {
  correct: "独立答对",
  assisted: "提示后答对",
  revealed: "已查看答案",
  incorrect: "答错",
  different: "与参考不同",
};
const results = Object.keys(shortResults) as Result[];
const defaultFilters: HistoryFilters = { days: "all", mode: "all", result: "all" };
const dateFormat = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "long", day: "numeric", weekday: "short" });
const timeFormat = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit" });

const assignmentStatusLabels: Record<string, string> = {
  pending: "待开始",
  in_progress: "进行中",
  overdue: "已逾期",
};

const reviewOutcomeLabels: Record<ReviewOutcome, string> = {
  pending: "待复习",
  retained: "稳固保持",
  improved: "攻克进步",
  needs_support: "仍需巩固",
};

type RecordsProps = {
  title: string;
  learnerName?: string;
  selected: string;
  collections: Collection[];
  onSelectCollection: (id: string) => void;
  cards: Card[];
  allCards: Card[];
  attempts: Attempt[] | null | undefined;
  profileAttempts: Attempt[] | null | undefined;
  learnerId: string;
  onPractice: (card: Card, mode: Mode) => void;
  onTasks: () => void;
};

// 一键下发调度：组装 payload 并创建任务，成功返回 null，失败返回给用户看的错误文案（同时写入页面提示条）。
type DispatchRecordsAssignment = (
  source: RecordsAssignmentSource,
  pairs: readonly RecordsAssignmentPair[],
) => Promise<string | null>;

// 一键下发按钮：沿用页面既有陪练按钮样式，题数在文案中明示，下发中禁用防重复点击。
function RecordsDispatchButton({
  text,
  busy,
  disabled,
  onClick,
}: {
  text: string;
  busy: boolean;
  disabled: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      className="records-practice-btn records-dispatch-btn"
      disabled={disabled}
      onClick={onClick}
    >
      {busy ? "正在下发…" : text}
    </button>
  );
}

// 根据题型复习时机与掌握状态返回胶囊按钮语义样式类名
function progressTone(entry: ReviewModeProgress): string {
  if (!entry.lastAttemptAt && !entry.lastResult) return "is-idle";
  if (entry.isDueToday) return "is-warn";
  if (entry.stage >= 3 || entry.nextReviewLabel.includes("天后") || entry.nextReviewLabel === "明天复习") {
    return "is-good";
  }
  return "is-neutral";
}

export function LearningRecords({
  title,
  learnerName,
  selected,
  collections,
  onSelectCollection,
  cards,
  allCards,
  attempts,
  profileAttempts,
  learnerId,
  onPractice,
  onTasks,
}: RecordsProps) {
  const history = useMemo(() => prepareHistory(attempts ?? []), [attempts]);
  const cardIndex = useMemo(() => new Map(allCards.map(card => [card.id, card])), [allCards]);
  const [now, setNow] = useState(() => new Date());

  useEffect(() => {
    const update = () => {
      const date = new Date();
      setNow(previous => (previous.toDateString() === date.toDateString() ? previous : date));
    };
    const timer = window.setInterval(update, 60000);
    window.addEventListener("focus", update);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", update);
    };
  }, []);

  const [assignments, setAssignments] = useState<Assignment[] | null>();
  useEffect(() => {
    let active = true;
    api<{ items: Assignment[] }>("/assignments").then(
      data => { if (active) setAssignments(data.items); },
      () => { if (active) setAssignments(null); },
    );
    return () => { active = false; };
  }, [learnerId]);

  const pendingTasks = useMemo(() => {
    if (!assignments) return undefined;
    return assignments.flatMap(assignment => {
      const target = assignment.targets.find(item => item.learnerId === learnerId);
      return !assignment.withdrawn && target && ["pending", "in_progress", "overdue"].includes(target.status)
        ? [{ assignment, target }]
        : [];
    });
  }, [assignments, learnerId]);

  // 可下发卡片所属卡片库范围（已归档/删除的卡片库不可经 assignments 接口下发，与后端校验一致）。
  const activeCollectionIds = useMemo(
    () => new Set(collections.filter((collection) => !collection.archived && !collection.deleted).map((collection) => collection.id)),
    [collections],
  );
  // 一键下发：每批一个 requestId 跟踪器，同指纹重试复用同一 ID 命中服务端幂等，避免重复下发；
  // 全部批次成功后删除跟踪器，下一次点击视为新意图。档案切换时清空跟踪器与提示。
  const assignmentTrackersRef = useRef(
    new Map<string, ReturnType<typeof createAssignmentCreateRequestTracker>>(),
  );
  const dispatchingRef = useRef(false);
  const [dispatchingSource, setDispatchingSource] = useState<RecordsAssignmentSource | null>(null);
  const [assignmentNotice, setAssignmentNotice] = useState<{ kind: "success" | "error"; text: string } | null>(null);
  useEffect(() => {
    assignmentTrackersRef.current.clear();
    setAssignmentNotice(null);
  }, [learnerId]);

  const dispatchAssignment = useCallback<DispatchRecordsAssignment>(async (source, pairs) => {
    if (dispatchingRef.current) return "任务正在下发中，请稍候。";
    const built = buildRecordsAssignment({
      source,
      learnerId,
      pairs,
      cardById: cardIndex,
      activeCollectionIds,
    });
    if (!built) {
      const text = "当前集合没有可下发的卡片（集合为空或卡片已不可用），未下发任务。";
      setAssignmentNotice({ kind: "error", text });
      return text;
    }
    dispatchingRef.current = true;
    setDispatchingSource(source);
    setAssignmentNotice(null);
    let completedChunks = 0;
    try {
      for (let index = 0; index < built.payloads.length; index++) {
        const payload = built.payloads[index];
        const key = `${source}:${index}`;
        let tracker = assignmentTrackersRef.current.get(key);
        if (!tracker) {
          tracker = createAssignmentCreateRequestTracker();
          assignmentTrackersRef.current.set(key, tracker);
        }
        const requestId = tracker.idFor(JSON.stringify(payload));
        await post<Assignment>("/assignments", { ...payload, requestId });
        completedChunks++;
      }
      for (let index = 0; index < built.payloads.length; index++) {
        assignmentTrackersRef.current.delete(`${source}:${index}`);
      }
      const text = built.payloads.length > 1
        ? `已分 ${built.payloads.length} 批下发任务「${built.title}」，共 ${built.totalQuestions} 题，可在任务页查看。`
        : `任务「${built.title}」已下发（共 ${built.totalQuestions} 题），可在任务页查看。`;
      setAssignmentNotice({ kind: "success", text });
      return null;
    } catch (err) {
      const detail = err instanceof Error ? err.message : String(err);
      // 接口失败明确提示错误、不假成功；已成功的批次保留跟踪器，重试同一入口不会重复下发。
      const text = completedChunks > 0
        ? `下发失败：${detail} 已成功下发 ${completedChunks}/${built.payloads.length} 批，请再次点击同一入口重试未下发部分，已下发的不会重复下发。`
        : `任务下发失败：${detail}`;
      setAssignmentNotice({ kind: "error", text });
      return text;
    } finally {
      dispatchingRef.current = false;
      setDispatchingSource(null);
    }
  }, [activeCollectionIds, cardIndex, learnerId]);

  const { total, correct, today } = summarizeHistory(history, now);
  const practicedCardsCount = useMemo(
    () => (attempts ? new Set(attempts.map(attempt => attempt.cardId)).size : 0),
    [attempts],
  );
  // 独立正确率按统一口径：分母 assessed（不含 different），无 assessed 时为空。
  const accuracy = learningMetricsFromAttempts(history.map(row => row.attempt)).independentAccuracy;

  return (
    <div className="learning-records">
      {/* 顶部页头：标题、当前档案徽章与任务快捷入口 */}
      <header className="records-hero" aria-labelledby="records-title">
        <div className="records-hero-main">
          <h1 id="records-title">{title}</h1>
          <span className="records-learner-pill">
            <UserRound size={14} aria-hidden="true" />
            {learnerName ? <>当前档案 <strong>{learnerName}</strong></> : "当前学习档案"}
          </span>
        </div>
        <button type="button" className="records-tasks-trigger" onClick={onTasks}>
          <ClipboardList size={15} aria-hidden="true" />
          <span>打开任务列表</span>
          {pendingTasks && pendingTasks.length > 0 && (
            <span className="records-tasks-badge" aria-label={`${pendingTasks.length} 项待完成任务`}>
              {pendingTasks.length}
            </span>
          )}
        </button>
      </header>

      {/* 一键下发结果提示：成功可跳转任务页查看，失败明示错误原因 */}
      {assignmentNotice && (
        <div
          className={`records-assignment-notice is-${assignmentNotice.kind}`}
          role={assignmentNotice.kind === "success" ? "status" : "alert"}
        >
          <span>{assignmentNotice.text}</span>
          {assignmentNotice.kind === "success" && (
            <button type="button" className="records-link-btn" onClick={onTasks}>
              查看任务
            </button>
          )}
          <button
            type="button"
            className="records-link-btn"
            aria-label="关闭下发提示"
            onClick={() => setAssignmentNotice(null)}
          >
            关闭
          </button>
        </div>
      )}

      {/* 家长视角：今日复习进展卡片 */}
      <DailyReviewOverview
        learnerId={learnerId}
        cards={cardIndex}
        refreshDeps={profileAttempts}
        onPractice={onPractice}
        activeCollectionIds={activeCollectionIds}
        dispatchingSource={dispatchingSource}
        onDispatchAssignment={dispatchAssignment}
      />

      {/* 模块一：全档案近七日洞察（左：近7日概览+待完成任务；右：建议陪练） */}
      <ProfileWeek
        assignments={assignments}
        pending={pendingTasks}
        attempts={profileAttempts}
        cards={cardIndex}
        now={now}
        onTasks={onTasks}
        onPractice={onPractice}
        learnerId={learnerId}
        activeCollectionIds={activeCollectionIds}
        dispatchingSource={dispatchingSource}
        onDispatchAssignment={dispatchAssignment}
      />

      {/* 模块二：当前卡片库范围统计与 4 列核心指标 */}
      <section className="panel records-scope-panel" aria-labelledby="records-scope-title">
        <div className="records-scope-bar">
          <div className="records-scope-heading">
            <h2 id="records-scope-title">
              <BookOpen size={17} aria-hidden="true" />
              卡片库数据
            </h2>
            <p id="records-scope-description">
              当前范围共 <strong>{cards.length}</strong> 张卡片 · 与学习和练习共用此范围
            </p>
          </div>
          <div className="records-scope-select">
            <span>当前卡片库</span>
            <UnitScopePicker
              collections={collections.filter(collection => !collection.archived && !collection.deleted)}
              cards={allCards}
              selected={selected}
              onSelect={onSelectCollection}
              title="选择当前卡片库"
              changeLabel="换卡片库"
            />
          </div>
        </div>

        {attempts == null ? (
          <p className="records-status-note" role="status">
            {attempts === null ? "暂时无法读取作答记录。" : "正在读取当前档案的作答记录…"}
          </p>
        ) : (
          <dl className="records-metrics">
            <div className="records-metric is-violet">
              <dt>
                <History size={15} aria-hidden="true" />
                累计作答次数
              </dt>
              <dd>{total}</dd>
              <span className="records-metric-sub">当前卡片库历史总计</span>
            </div>
            <div className="records-metric is-emerald">
              <dt>
                <CheckCircle2 size={15} aria-hidden="true" />
                独立答对
              </dt>
              <dd>{correct}</dd>
              <span className="records-metric-sub">
                {accuracy === null ? "尚无作答数据" : `独立正确率 ${accuracy}%`}
              </span>
            </div>
            <div className="records-metric is-amber">
              <dt>
                <Flame size={15} aria-hidden="true" />
                今日作答次数
              </dt>
              <dd>{today}</dd>
              <span className="records-metric-sub">
                {today > 0 ? "今天保持练习状态" : "今天还没开始练习"}
              </span>
            </div>
            <div className="records-metric is-sky">
              <dt>
                <Layers size={15} aria-hidden="true" />
                累计练过卡片
              </dt>
              <dd>{practicedCardsCount}</dd>
              <span className="records-metric-sub">
                {cards.length > 0 ? `覆盖 ${Math.min(practicedCardsCount, cards.length)} / ${cards.length} 张` : "当前范围暂无卡片"}
              </span>
            </div>
          </dl>
        )}
      </section>

      {/* 模块三 & 模块四：作答记录时间轴与卡片巩固进度 */}
      {attempts && (
        <AttemptHistory
          key={`history:${selected}`}
          history={history}
          cards={cardIndex}
          now={now}
          onPractice={onPractice}
          collections={collections}
        />
      )}
      <CardProgress
        learnerId={learnerId}
        selected={selected}
        cards={cards}
        attempts={attempts ?? []}
        now={now}
        onPractice={onPractice}
        activeCollectionIds={activeCollectionIds}
        dispatchingSource={dispatchingSource}
        onDispatchAssignment={dispatchAssignment}
      />
    </div>
  );
}

/**
 * 家长视角「今日复习进展」卡片：展示今日复习安排、完成与作业命中数、攻克进步词与仍需陪练词。
 */
function DailyReviewOverview({
  learnerId,
  cards,
  refreshDeps,
  onPractice,
  activeCollectionIds,
  dispatchingSource,
  onDispatchAssignment,
}: {
  learnerId: string;
  cards: Map<string, Card>;
  refreshDeps: Attempt[] | null | undefined;
  onPractice: RecordsProps["onPractice"];
  activeCollectionIds: ReadonlySet<string>;
  dispatchingSource: RecordsAssignmentSource | null;
  onDispatchAssignment: DispatchRecordsAssignment;
}) {
  const [todayData, setTodayData] = useState<ReviewTodayResponse | null>();
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let active = true;
    setLoading(true);
    void fetchDailyReviewToday(learnerId)
      .then((res) => {
        if (active) setTodayData(res);
      })
      .catch(() => {
        if (active) setTodayData(null);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [learnerId, refreshDeps]);

  const improvedItems = useMemo(
    () => (todayData?.items ?? []).filter((item) => item.outcome === "improved"),
    [todayData],
  );
  const supportItems = useMemo(
    () => (todayData?.items ?? []).filter((item) => item.outcome === "needs_support"),
    [todayData],
  );
  // 「仍需陪练的词」一键下发集合与当前展示列表同源（supportItems 的卡片+题型），仅剔除不可用卡片；
  // 可下发为空时不渲染按钮，与页面展示一致。
  const supportPairs = useMemo<RecordsAssignmentPair[]>(
    () => supportItems.map((item) => ({ cardId: item.cardId, mode: item.mode })),
    [supportItems],
  );
  const supportBuilt = useMemo(
    () => buildRecordsAssignment({
      source: "support",
      learnerId,
      pairs: supportPairs,
      cardById: cards,
      activeCollectionIds,
    }),
    [supportPairs, learnerId, cards, activeCollectionIds],
  );

  return (
    <section className="panel records-daily-review" aria-labelledby="records-daily-review-title">
      <div className="records-card-head">
        <div>
          <h2 id="records-daily-review-title">
            <Sparkles size={17} aria-hidden="true" />
            今日复习进展
          </h2>
          <p className="records-card-desc">
            跟踪当天记忆曲线复测计划、家庭作业命中与孩子的攻克进步情况
          </p>
        </div>
        <div className="records-daily-tags">
          {todayData?.planDate && (
            <span className="records-scope-tag">{todayData.planDate}</span>
          )}
          {todayData && (
            <span
              className={`records-daily-status-pill${
                todayData.summary.total === 0
                  ? " is-idle"
                  : todayData.summary.allCompleted
                    ? " is-done"
                    : " is-pending"
              }`}
            >
              {todayData.summary.total === 0
                ? "今日无到期"
                : todayData.summary.allCompleted
                  ? "今日已完成"
                  : `还剩 ${todayData.summary.remaining} 题`}
            </span>
          )}
        </div>
      </div>

      {loading && !todayData ? (
        <p className="records-status-note" role="status">正在读取今日复习进展…</p>
      ) : todayData == null ? (
        <p className="records-status-note">
          暂时无法读取今日复习进展（离线状态下可查看下方本地学习记录）。
        </p>
      ) : (
        <>
          <div className="records-daily-kpis">
            <div className="records-week-kpi">
              <strong>{todayData.summary.total}</strong>
              <span>今日安排题数</span>
            </div>
            <div className="records-week-kpi">
              <strong>
                {todayData.summary.completed} / {todayData.summary.total}
              </strong>
              <span>
                已完成
                {todayData.summary.completedViaAssignment > 0
                  ? `（作业命中 ${todayData.summary.completedViaAssignment} 题）`
                  : ""}
              </span>
            </div>
            <div className="records-week-kpi is-highlight">
              <strong>{todayData.summary.improved}</strong>
              <span>攻克进步（上次不会这次会）</span>
            </div>
            <div className="records-week-kpi is-support">
              <strong>{todayData.summary.needsSupport}</strong>
              <span>
                仍需陪练
                {todayData.summary.needsSupportRetriedCorrect > 0
                  ? `（${todayData.summary.needsSupportRetriedCorrect} 题重试答对）`
                  : ""}
              </span>
            </div>
          </div>

          <p className="records-daily-headline">{todayData.summary.headline}</p>

          {improvedItems.length > 0 && (
            <div className="records-daily-highlight-box">
              <span className="records-daily-highlight-label">攻克进步</span>
              <div className="records-daily-word-pills">
                {improvedItems.map((item) => (
                  <span
                    key={`${item.cardId}:${item.mode}`}
                    className="records-improved-badge"
                  >
                    {item.card?.word ?? cards.get(item.cardId)?.word ?? "未知卡片"} ·{" "}
                    {modeNames[item.mode]}
                  </span>
                ))}
              </div>
            </div>
          )}

          {supportItems.length > 0 && (
            <div className="records-daily-support-box">
              <div className="records-subhead">
                <h3>仍需陪练的词（{supportItems.length}）</h3>
                {supportBuilt && (
                  <RecordsDispatchButton
                    text={`一键下发任务（${supportBuilt.totalQuestions} 题）`}
                    busy={dispatchingSource === "support"}
                    disabled={dispatchingSource !== null}
                    onClick={() => void onDispatchAssignment("support", supportPairs)}
                  />
                )}
              </div>
              <ul className="records-daily-support-list" role="list">
                {supportItems.map((item) => {
                  const targetCard = item.card ?? cards.get(item.cardId);
                  return (
                    <li key={`${item.cardId}:${item.mode}`} className="records-daily-support-item">
                      <div className="records-daily-support-info">
                        <strong>{targetCard?.word ?? "卡片已不可用"}</strong>
                        <span className="records-mode-tag">{modeNames[item.mode]}</span>
                        <span className="records-tag-muted">{item.collectionName || "未分组"}</span>
                        <span className={`records-result-pill is-${item.firstResult || "incorrect"}`}>
                          {shortResults[item.firstResult as Result] ?? "需巩固"}
                        </span>
                        {item.retriedCorrect && (
                          <span className="records-improved-badge">重试已答对</span>
                        )}
                      </div>
                      {targetCard && !targetCard.deleted && (
                        <button
                          type="button"
                          className="records-practice-btn"
                          onClick={() => onPractice(targetCard, item.mode)}
                        >
                          <RotateCcw size={13} aria-hidden="true" />
                          陪练
                        </button>
                      )}
                    </li>
                  );
                })}
              </ul>
            </div>
          )}

          {todayData.items.length > 0 && (
            <details className="records-daily-details">
              <summary>
                <span>查看今日完整安排（{todayData.items.length} 题）</span>
                <ChevronDown size={16} aria-hidden="true" />
              </summary>
              <ul className="records-daily-plan-list" role="list">
                {todayData.items.map((item) => {
                  const targetCard = item.card ?? cards.get(item.cardId);
                  return (
                    <li key={`${item.cardId}:${item.mode}`} className="records-daily-plan-row">
                      <div className="records-daily-plan-main">
                        <div className="records-daily-plan-word">
                          <strong>{targetCard?.word ?? "卡片已不可用"}</strong>
                          {targetCard?.meaning && (
                            <span className="records-daily-plan-meaning">{targetCard.meaning}</span>
                          )}
                        </div>
                        <div className="records-daily-plan-tags">
                          <span className="records-mode-tag">{modeNames[item.mode]}</span>
                          <span className="records-tag-muted">{item.collectionName || "未分组"}</span>
                          <span className={`records-outcome-pill is-${item.outcome}`}>
                            {item.unavailable ? "已移除" : reviewOutcomeLabels[item.outcome]}
                          </span>
                          {item.source === "assignment" && (
                            <span className="records-assignment-pill">家庭作业已完成</span>
                          )}
                          {item.retriedCorrect && (
                            <span className="records-improved-badge">重试已答对</span>
                          )}
                        </div>
                      </div>
                      <div className="records-daily-plan-meta">
                        <span>安排原因：{item.reason || "到期复测"}</span>
                        <span>
                          {item.unavailable
                            ? "卡片已删除"
                            : !item.stageAdvanced && item.firstResult === "correct"
                              ? `间隔不足 20 小时，保持当前阶段（阶段 ${item.stage}）· ${item.nextReviewLabel}`
                              : `阶段 ${item.stage} · ${item.nextReviewLabel}${item.nextDueDate ? `（${item.nextDueDate}）` : ""}`}
                        </span>
                      </div>
                      {targetCard && !targetCard.deleted && (
                        <button
                          type="button"
                          className="records-practice-btn"
                          onClick={() => onPractice(targetCard, item.mode)}
                        >
                          <RotateCcw size={13} aria-hidden="true" />
                          陪练
                        </button>
                      )}
                    </li>
                  );
                })}
              </ul>
            </details>
          )}
        </>
      )}
    </section>
  );
}

function ProfileWeek({
  assignments,
  pending,
  attempts,
  cards,
  now,
  onTasks,
  onPractice,
  learnerId,
  activeCollectionIds,
  dispatchingSource,
  onDispatchAssignment,
}: {
  assignments: Assignment[] | null | undefined;
  pending: { assignment: Assignment; target: Assignment["targets"][number] }[] | undefined;
  attempts: RecordsProps["profileAttempts"];
  cards: Map<string, Card>;
  now: Date;
  onTasks: RecordsProps["onTasks"];
  onPractice: RecordsProps["onPractice"];
  learnerId: string;
  activeCollectionIds: ReadonlySet<string>;
  dispatchingSource: RecordsAssignmentSource | null;
  onDispatchAssignment: DispatchRecordsAssignment;
}) {
  const week = useMemo(() => summarizeWeek(prepareHistory(attempts ?? []), now), [attempts, now]);
  // 「建议陪练」一键下发集合与卡片当前展示的前 3 项薄弱词同源（slice(0, 3) 的每项首条作答卡片+题型）。
  const suggestedPairs = useMemo<RecordsAssignmentPair[]>(
    () => week.difficulties.slice(0, 3).map((evidence) => {
      const { attempt } = evidence[0];
      return { cardId: attempt.cardId, mode: attempt.mode };
    }),
    [week],
  );
  const suggestedBuilt = useMemo(
    () => buildRecordsAssignment({
      source: "suggested",
      learnerId,
      pairs: suggestedPairs,
      cardById: cards,
      activeCollectionIds,
    }),
    [suggestedPairs, learnerId, cards, activeCollectionIds],
  );

  return (
    <section className="records-week-grid" aria-labelledby="profile-week-title">
      {/* 左侧卡片：档案近七日概览 + 待完成任务 */}
      <div className="panel records-week-card">
        <div className="records-card-head">
          <div>
            <h2 id="profile-week-title">
              <Calendar size={17} aria-hidden="true" />
              档案近七日
            </h2>
            <p className="records-card-desc">跨全部卡片库统计当前档案最近 7 天的活跃表现</p>
          </div>
          <span className="records-scope-tag">全档案</span>
        </div>

        {attempts == null ? (
          <p className="records-status-note">
            {attempts === null ? "暂时无法读取作答记录。" : "正在读取作答记录…"}
          </p>
        ) : week.attempts === 0 ? (
          <div className="records-empty-box">
            <p>近七日暂无作答记录，去挑一个卡片库开始今天的练习吧。</p>
          </div>
        ) : (
          <div className="records-week-kpis">
            <div className="records-week-kpi">
              <strong>{week.attempts}</strong>
              <span>近 7 日作答</span>
            </div>
            <div className="records-week-kpi">
              <strong>{week.cards}</strong>
              <span>练过不同卡片</span>
            </div>
            <div className="records-week-kpi is-highlight" title="曾答错、在之后日期同题型独立答对的卡片数量">
              <strong>{week.correctedCards}</strong>
              <span>错题独立攻克</span>
            </div>
          </div>
        )}

        <div className="records-week-divider" />

        <div className="records-tasks-block">
          <div className="records-subhead">
            <h3>待完成任务</h3>
            <button type="button" className="records-link-btn" onClick={onTasks}>
              全部任务
            </button>
          </div>

          {pending?.length ? (
            <ul className="records-task-list" role="list">
              {pending.slice(0, 4).map(({ assignment, target }) => {
                const percent = target.totalQuestions > 0
                  ? Math.min(100, Math.round((target.answeredCount / target.totalQuestions) * 100))
                  : 0;
                return (
                  <li key={assignment.id} className={`records-task-item is-${target.status}`}>
                    <div className="records-task-top">
                      <span className="records-task-title">{assignment.title}</span>
                      <span className={`records-task-status is-${target.status}`}>
                        {assignmentStatusLabels[target.status] ?? target.status}
                      </span>
                    </div>
                    <div className="records-task-progress">
                      <div className="records-task-bar" aria-hidden="true">
                        <span style={{ width: `${percent}%` }} />
                      </div>
                      <small>
                        已完成 {target.answeredCount}/{target.totalQuestions} 题
                      </small>
                    </div>
                  </li>
                );
              })}
            </ul>
          ) : (
            <div className="records-empty-inline">
              <CheckCircle2 size={16} aria-hidden="true" />
              <span>
                {assignments === null
                  ? "暂时无法读取任务。"
                  : assignments
                    ? "当前没有待完成任务，可以自由安排巩固练习。"
                    : "正在读取任务…"}
              </span>
            </div>
          )}
        </div>
      </div>

      {/* 右侧卡片：建议陪练（薄弱项） */}
      <div className="panel records-coach-card">
        <div className="records-card-head">
          <div>
            <h2>
              <Sparkles size={17} aria-hidden="true" />
              建议陪练
            </h2>
            <p className="records-card-desc">近 7 日答错或依赖提示的卡片，点击即可立即复练</p>
          </div>
          {week.difficulties.length > 0 && (
            <span className="records-count-pill">{Math.min(week.difficulties.length, 3)} 项重点</span>
          )}
        </div>

        {attempts == null ? (
          <p className="records-status-note">
            {attempts === null ? "暂时无法读取作答记录。" : "正在分析薄弱卡片…"}
          </p>
        ) : week.difficulties.length === 0 ? (
          <div className="records-empty-box is-positive">
            <CheckCircle2 size={20} aria-hidden="true" />
            <div>
              <strong>近七日表现稳定</strong>
              <p>暂无需要重点陪练的失误卡片，继续保持！</p>
            </div>
          </div>
        ) : (
          <div className="records-coach-list">
            {week.difficulties.slice(0, 3).map(evidence => {
              const { attempt } = evidence[0];
              const card = cards.get(attempt.cardId);
              return (
                <div key={`${attempt.cardId}:${attempt.mode}`} className="records-coach-item">
                  <div className="records-coach-row">
                    <div className="records-coach-info">
                      <strong className="records-coach-word">{card?.word ?? "卡片已不可用"}</strong>
                      <div className="records-coach-meta">
                        <span className="records-mode-tag">{modeNames[attempt.mode]}</span>
                        <span className={`records-result-pill is-${attempt.result}`}>
                          {shortResults[attempt.result]}
                        </span>
                        <time className="records-coach-date" dateTime={attempt.createdAt}>
                          {evidence[0].day}
                        </time>
                      </div>
                    </div>
                    {card && !card.deleted && (
                      <button
                        type="button"
                        className="records-practice-btn"
                        onClick={() => onPractice(card, attempt.mode)}
                      >
                        <RotateCcw size={13} aria-hidden="true" />
                        再练
                      </button>
                    )}
                  </div>

                  <details className="records-coach-details">
                    <summary>
                      <span>查看近期 {evidence.length} 次作答与参考答案</span>
                      <ChevronDown size={15} aria-hidden="true" />
                    </summary>
                    <div className="records-coach-evidence">
                      <ul role="list">
                        {evidence.map(row => (
                          <li key={row.attempt.id}>
                            <time dateTime={row.attempt.createdAt}>
                              {row.day} {timeFormat.format(row.timestamp)}
                            </time>
                            <span className={`records-result-dot is-${row.attempt.result}`}>
                              {shortResults[row.attempt.result]}
                            </span>
                            <span className="records-coach-answer">
                              作答：{row.attempt.answer || "（未填写）"}
                            </span>
                          </li>
                        ))}
                      </ul>
                      {card && (
                        <p className="records-coach-ref">
                          参考答案：<strong>{classicFeedback(card, attempt.mode, attempt.result).reference}</strong>
                        </p>
                      )}
                    </div>
                  </details>
                </div>
              );
            })}
          </div>
        )}
        {suggestedBuilt && (
          <div className="records-dispatch-row">
            <RecordsDispatchButton
              text={`一键下发任务（${suggestedBuilt.totalQuestions} 题）`}
              busy={dispatchingSource === "suggested"}
              disabled={dispatchingSource !== null}
              onClick={() => void onDispatchAssignment("suggested", suggestedPairs)}
            />
          </div>
        )}
      </div>
    </section>
  );
}

function AttemptHistory({
  history,
  cards,
  now,
  onPractice,
  collections,
}: {
  history: DatedAttempt[];
  cards: Map<string, Card>;
  now: Date;
  onPractice: RecordsProps["onPractice"];
  collections: Collection[];
}) {
  const heading = useRef<HTMLHeadingElement>(null);
  const [filters, setFilters] = useState(defaultFilters);
  const [page, setPage] = useState(1);
  const matches = useMemo(() => filterHistory(history, filters, now), [history, filters, now]);
  const pagination = paginateRecords(matches, page, 12);
  const groups = groupHistoryByDay(pagination.items);
  const days = useMemo(() => groupHistoryByDay(matches), [matches]);
  const collectionNames = useMemo(() => new Map(collections.map(item => [item.id, item.name])), [collections]);

  const filter = (change: Partial<HistoryFilters>) => {
    setFilters(previous => ({ ...previous, ...change }));
    setPage(1);
  };

  const hasActiveFilter = filters.days !== "all" || filters.mode !== "all" || filters.result !== "all";

  return (
    <section className="panel records-history" aria-labelledby="records-history-title">
      <div className="records-section-head">
        <div>
          <h2 id="records-history-title" ref={heading} tabIndex={-1}>作答记录</h2>
          <p className="records-card-desc">按日期回溯每次作答详情，点击记录可展开答案对比并一键重练</p>
        </div>
        {history.length > 0 && (
          <div className="records-section-tools">
            <span className="records-count" role="status">
              {pagination.total
                ? `显示第 ${pagination.first}–${pagination.last} 条，共 ${pagination.total} 条`
                : "没有符合条件的记录"}
            </span>
            {hasActiveFilter && (
              <button
                type="button"
                className="records-reset-btn"
                onClick={() => {
                  setFilters(defaultFilters);
                  setPage(1);
                }}
              >
                重置筛选
              </button>
            )}
          </div>
        )}
      </div>

      {history.length === 0 ? (
        <div className="records-empty-box" role="status">
          <p>当前卡片库范围还没有作答记录。</p>
        </div>
      ) : (
        <>
          <div className="records-filters">
            <label>
              <span>日期范围</span>
              <select
                value={filters.days}
                onChange={event => filter({ days: event.currentTarget.value as HistoryFilters["days"] })}
              >
                <option value="all">全部日期</option>
                <option value="7">近 7 天</option>
                <option value="30">近 30 天</option>
              </select>
            </label>
            <label>
              <span>题型</span>
              <select
                value={filters.mode}
                onChange={event => filter({ mode: event.currentTarget.value as HistoryFilters["mode"] })}
              >
                <option value="all">全部题型</option>
                {modes.map(mode => (
                  <option key={mode} value={mode}>{modeNames[mode]}</option>
                ))}
              </select>
            </label>
            <label>
              <span>作答结果</span>
              <select
                value={filters.result}
                onChange={event => filter({ result: event.currentTarget.value as HistoryFilters["result"] })}
              >
                <option value="all">全部结果</option>
                {results.map(result => (
                  <option key={result} value={result}>{shortResults[result]}</option>
                ))}
              </select>
            </label>
          </div>

          {pagination.total === 0 ? (
            <div className="records-empty-box">
              <p>没有符合当前筛选条件的作答记录，试试放宽筛选范围。</p>
            </div>
          ) : (
            Array.from(groups, ([day, rows]) => {
              const daily = new Map<string, Set<string>>();
              for (const { attempt } of days.get(day) ?? []) {
                const card = cards.get(attempt.cardId);
                const label = !card
                  ? "卡片已不可用"
                  : !card.collectionId
                    ? "未分组"
                    : collectionNames.get(card.collectionId) ?? "卡片库已不可用";
                const ids = daily.get(label) ?? new Set<string>();
                ids.add(attempt.cardId);
                daily.set(label, ids);
              }

              return (
                <div key={day} className="records-day">
                  <div className="records-day-head">
                    <div className="records-day-title">
                      <h3>{day ? <time dateTime={day}>{dateFormat.format(rows[0].timestamp)}</time> : "日期未知"}</h3>
                      <span className="records-day-total">{days.get(day)?.length ?? rows.length} 次作答</span>
                    </div>
                    <ul className="records-day-tags" aria-label="当日卡片库统计" role="list">
                      {Array.from(daily, ([label, ids]) => (
                        <li key={label}>{label} · {ids.size} 张</li>
                      ))}
                    </ul>
                  </div>

                  <ul className="records-attempt-list" role="list">
                    {rows.map(({ attempt, timestamp }) => {
                      const card = cards.get(attempt.cardId);
                      return (
                        <li key={attempt.id}>
                          <details className="records-attempt">
                            <summary>
                              {day && (
                                <time className="records-attempt-time" dateTime={attempt.createdAt}>
                                  {timeFormat.format(timestamp)}
                                </time>
                              )}
                              <span className="records-attempt-title">
                                <strong>{card?.word ?? "卡片已不可用"}</strong>
                                <span className="records-attempt-badges">
                                  <span className="records-mode-tag">{modeNames[attempt.mode]}</span>
                                  <span className={`records-result-pill is-${attempt.result}`}>
                                    {shortResults[attempt.result]}
                                  </span>
                                </span>
                              </span>
                              <ChevronDown size={17} aria-hidden="true" />
                            </summary>

                            <div className="records-attempt-detail">
                              <p className="records-attempt-summary-text">{resultLabels[attempt.result]}</p>
                              <dl>
                                <div>
                                  <dt>你的答案</dt>
                                  <dd>{attempt.answer || "（未填写）"}</dd>
                                </div>
                                {card && (
                                  <div>
                                    <dt>参考答案</dt>
                                    <dd>{classicFeedback(card, attempt.mode, attempt.result).reference}</dd>
                                  </div>
                                )}
                                <div>
                                  <dt>语音播放</dt>
                                  <dd>{attempt.replays} 次</dd>
                                </div>
                              </dl>
                              {card && !card.deleted && (
                                <div className="records-attempt-actions">
                                  <button
                                    type="button"
                                    className="records-practice-btn"
                                    onClick={() => onPractice(card, attempt.mode)}
                                  >
                                    <RotateCcw size={13} aria-hidden="true" />
                                    再练这一题
                                  </button>
                                </div>
                              )}
                            </div>
                          </details>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              );
            })
          )}

          <RecordsPagination
            label="作答记录分页"
            {...pagination}
            onPage={next => {
              setPage(next);
              heading.current?.focus();
            }}
          />
        </>
      )}
    </section>
  );
}

function CardProgress({
  learnerId,
  selected,
  cards,
  attempts,
  now,
  onPractice,
  activeCollectionIds,
  dispatchingSource,
  onDispatchAssignment,
}: {
  learnerId: string;
  selected: string;
  cards: Card[];
  attempts: Attempt[];
  now: Date;
  onPractice: RecordsProps["onPractice"];
  activeCollectionIds: ReadonlySet<string>;
  dispatchingSource: RecordsAssignmentSource | null;
  onDispatchAssignment: DispatchRecordsAssignment;
}) {
  const [opened, setOpened] = useState(false);
  const [remoteProgress, setRemoteProgress] = useState<ReviewProgressResponse | null>();
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let active = true;
    setLoading(true);
    void fetchReviewProgress(learnerId, selected)
      .then((res) => {
        if (active) setRemoteProgress(res);
      })
      .catch(() => {
        // 离线或接口失败时平滑降级到本地 indexProgress
        if (active) setRemoteProgress(null);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [learnerId, selected, attempts]);

  return (
    <details
      className="panel records-review"
      onToggle={event => {
        if (event.currentTarget.open) setOpened(true);
      }}
    >
      <summary>
        <div className="records-review-title">
          <h2>卡片巩固进度</h2>
          <span className="records-count-pill">{cards.length} 张卡片</span>
          {remoteProgress && (
            <>
              <span className="records-summary-chip is-due">
                全部已到期 {remoteProgress.counts.dueCards} 张
              </span>
              <span className="records-summary-chip is-today">
                今日安排 {remoteProgress.counts.todayPlanCount} 题
              </span>
            </>
          )}
        </div>
        <ChevronDown size={18} aria-hidden="true" />
      </summary>
      <div className="records-review-body">
        <p className="records-review-rule">
          独立答对后按 <strong>1、3、7、14 天</strong> 阶梯复习；间隔不足 20 小时的正确作答不推进巩固阶段；失误或提示后 10 分钟再练。
        </p>
        {opened && (
          cards.length === 0 ? (
            <div className="records-empty-box">
              <p>当前卡片库没有卡片。</p>
            </div>
          ) : (
            <CardProgressList
              cards={cards}
              attempts={attempts}
              learnerId={learnerId}
              remoteProgress={remoteProgress}
              loading={loading}
              now={now}
              onPractice={onPractice}
              activeCollectionIds={activeCollectionIds}
              dispatchingSource={dispatchingSource}
              onDispatchAssignment={onDispatchAssignment}
            />
          )
        )}
      </div>
    </details>
  );
}

function CardProgressList({
  cards,
  attempts,
  learnerId,
  remoteProgress,
  loading,
  now,
  onPractice,
  activeCollectionIds,
  dispatchingSource,
  onDispatchAssignment,
}: {
  cards: Card[];
  attempts: Attempt[];
  learnerId: string;
  remoteProgress: ReviewProgressResponse | null | undefined;
  loading: boolean;
  now: Date;
  onPractice: RecordsProps["onPractice"];
  activeCollectionIds: ReadonlySet<string>;
  dispatchingSource: RecordsAssignmentSource | null;
  onDispatchAssignment: DispatchRecordsAssignment;
}) {
  const count = useRef<HTMLParagraphElement>(null);
  // 当前档案的今日复习题数上限（家长在设置页调整）；拉取失败时文案回退为通用表述。
  const [reviewLimit, setReviewLimit] = useState<number | undefined>(undefined);
  useEffect(() => {
    let active = true;
    setReviewLimit(undefined);
    if (!learnerId) return;
    void api<{ reviewLimit: number }>(`/learners/${learnerId}/daily-settings`)
      .then((settings) => {
        if (active) setReviewLimit(settings.reviewLimit);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [learnerId]);
  const [query, setQuery] = useState("");
  const [scopeFilter, setScopeFilter] = useState<"all" | "due" | "today">("all");
  const [page, setPage] = useState(1);
  const localProgress = useMemo(() => indexProgress(attempts), [attempts]);
  const progressMap = useMemo(
    () => (remoteProgress ? indexReviewProgress(remoteProgress) : undefined),
    [remoteProgress],
  );
  const sorted = useMemo(() => sortCardsByEnglish(cards), [cards]);
  const nowMs = now.getTime();

  const cardRows = useMemo(
    () =>
      sorted.map((card) => ({
        card,
        entries: buildCardProgressEntries(card, progressMap, localProgress, nowMs),
      })),
    [sorted, progressMap, localProgress, nowMs],
  );

  const filterCounts = useMemo(() => {
    let due = 0;
    let today = 0;
    for (const row of cardRows) {
      if (row.entries.some((entry) => entry.isDueToday)) due++;
      if (row.entries.some((entry) => entry.inTodayPlan)) today++;
    }
    return { all: cardRows.length, due, today };
  }, [cardRows]);

  // 一键下发集合与下方筛选胶囊同口径、按全量 cardRows 计算（不随搜索词/分页变化）：
  // 今日安排取 inTodayPlan 条目，全部已到期取 isDueToday 条目，均为卡片+题型 pair。
  const cardById = useMemo(() => new Map(cards.map((card) => [card.id, card])), [cards]);
  const todayPairs = useMemo<RecordsAssignmentPair[]>(
    () => cardRows.flatMap(({ card, entries }) =>
      entries.filter((entry) => entry.inTodayPlan).map((entry) => ({ cardId: card.id, mode: entry.mode }))),
    [cardRows],
  );
  const duePairs = useMemo<RecordsAssignmentPair[]>(
    () => cardRows.flatMap(({ card, entries }) =>
      entries.filter((entry) => entry.isDueToday).map((entry) => ({ cardId: card.id, mode: entry.mode }))),
    [cardRows],
  );
  const todayBuilt = useMemo(
    () => buildRecordsAssignment({
      source: "today",
      learnerId,
      pairs: todayPairs,
      cardById,
      activeCollectionIds,
    }),
    [todayPairs, learnerId, cardById, activeCollectionIds],
  );
  const dueBuilt = useMemo(
    () => buildRecordsAssignment({
      source: "due",
      learnerId,
      pairs: duePairs,
      cardById,
      activeCollectionIds,
    }),
    [duePairs, learnerId, cardById, activeCollectionIds],
  );
  // 「全部已到期」下发前确认弹窗：未确认不下发，确认后才调用下发；下发失败保留弹窗并提示错误。
  const [dueConfirmOpen, setDueConfirmOpen] = useState(false);
  const [dueConfirmError, setDueConfirmError] = useState<string | null>(null);
  const dueBusy = dispatchingSource === "due";
  const closeDueConfirm = () => {
    if (dueBusy) return;
    setDueConfirmOpen(false);
    setDueConfirmError(null);
  };

  const term = query.trim().toLowerCase();
  const matches = useMemo(
    () =>
      cardRows.filter(({ card, entries }) => {
        if (scopeFilter === "due" && !entries.some((e) => e.isDueToday)) return false;
        if (scopeFilter === "today" && !entries.some((e) => e.inTodayPlan)) return false;
        if (!term) return true;
        return (
          card.word.toLowerCase().includes(term) ||
          card.meaning.toLowerCase().includes(term)
        );
      }),
    [cardRows, scopeFilter, term],
  );
  const pagination = paginateRecords(matches, page, 8);

  return (
    <>
      <div className="records-progress-filters-bar">
        <div className="records-progress-pills" role="group" aria-label="按复习状态筛选卡片">
          <button
            type="button"
            className={`records-filter-pill${scopeFilter === "all" ? " is-active" : ""}`}
            aria-pressed={scopeFilter === "all"}
            onClick={() => {
              setScopeFilter("all");
              setPage(1);
            }}
          >
            全部（{filterCounts.all}）
          </button>
          <button
            type="button"
            className={`records-filter-pill${scopeFilter === "due" ? " is-active" : ""}`}
            aria-pressed={scopeFilter === "due"}
            onClick={() => {
              setScopeFilter("due");
              setPage(1);
            }}
          >
            全部已到期（{filterCounts.due}）
          </button>
          <button
            type="button"
            className={`records-filter-pill${scopeFilter === "today" ? " is-active" : ""}`}
            aria-pressed={scopeFilter === "today"}
            onClick={() => {
              setScopeFilter("today");
              setPage(1);
            }}
          >
            今日安排（{filterCounts.today}）
          </button>
        </div>
        <p className="records-progress-tip">
          「全部已到期」包含所有已到复习日的卡片；「今日安排」是系统每天从中精选的{reviewLimit !== undefined ? `最多 ${reviewLimit} 题` : "一定数量的题目（可在设置中调整）"}，避免一次复习堆积过多。
          {remoteProgress === null && !loading && "（当前为离线模式，使用本地记录计算，暂未显示今日安排）"}
        </p>
        {(todayBuilt || dueBuilt) && (
          <div className="records-dispatch-row">
            {todayBuilt && (
              <RecordsDispatchButton
                text={`一键下发今日安排（${todayBuilt.totalQuestions} 题）`}
                busy={dispatchingSource === "today"}
                disabled={dispatchingSource !== null}
                onClick={() => void onDispatchAssignment("today", todayPairs)}
              />
            )}
            {dueBuilt && (
              <RecordsDispatchButton
                text={`一键下发全部已到期（${dueBuilt.totalQuestions} 题）`}
                busy={dueBusy}
                disabled={dispatchingSource !== null}
                onClick={() => {
                  setDueConfirmError(null);
                  setDueConfirmOpen(true);
                }}
              />
            )}
          </div>
        )}
      </div>

      <div className="records-search-bar">
        <label className="records-search">
          <span className="records-search-label">搜索卡片</span>
          <div className="records-search-input-wrap">
            <Search size={15} aria-hidden="true" />
            <input
              type="search"
              placeholder="输入英文或中文关键词筛选…"
              value={query}
              onChange={event => {
                setQuery(event.currentTarget.value);
                setPage(1);
              }}
            />
          </div>
        </label>
        <p className="records-count" tabIndex={-1} ref={count} role="status">
          {pagination.total
            ? `显示第 ${pagination.first}–${pagination.last} 张，共 ${pagination.total} 张`
            : "没有找到符合条件的卡片。"}
        </p>
      </div>

      {pagination.total === 0 ? (
        <div className="records-empty-box" style={{ marginTop: 14 }}>
          <p>当前筛选条件下暂无卡片，可以切换上方筛选胶囊或清空搜索词。</p>
        </div>
      ) : (
        <ul role="list" className="records-card-list">
          {pagination.items.map(({ card, entries }) => {
            const learnedNotes = entries.filter(
              (entry) => entry.detailNote || entry.lastAttemptAt,
            );
            return (
              <li key={card.id}>
                <div className="records-card-head-line">
                  <span className="records-card-word">{card.word}</span>
                  {card.meaning && (
                    <span className="records-card-meaning">{card.meaning}</span>
                  )}
                </div>
                <div role="group" aria-label={`${card.word} 各适用题型巩固状态`} className="records-mode-list">
                  {entries.map((entry) => (
                    <button
                      key={entry.mode}
                      type="button"
                      className={`records-mode-pill ${progressTone(entry)}`}
                      title={`点击立即陪练「${card.word}」的${modeNames[entry.mode]}`}
                      onClick={() => onPractice(card, entry.mode)}
                    >
                      <span className="records-mode-timing">
                        {modeNames[entry.mode]} · {entry.nextReviewLabel}
                      </span>
                      {entry.inTodayPlan && (
                        <span className="records-today-badge">今日</span>
                      )}
                      <span className="records-mastery-chip">{entry.masteryLabel}</span>
                    </button>
                  ))}
                </div>
                {learnedNotes.length > 0 && (
                  <ul className="records-card-notes" role="list" aria-label="掌握度与调度依据">
                    {learnedNotes.map((entry) => (
                      <li key={entry.mode}>
                        <strong>{modeNames[entry.mode]}</strong>
                        <span className="records-note-mastery">（{entry.masteryLabel}）</span>：
                        <span>{entry.detailNote || "已有作答记录"}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            );
          })}
        </ul>
      )}

      <RecordsPagination
        label="卡片巩固分页"
        {...pagination}
        onPage={next => {
          setPage(next);
          count.current?.focus();
        }}
      />

      <ModalDialog
        open={dueConfirmOpen}
        title="确认下发全部已到期任务"
        busy={dueBusy}
        onClose={closeDueConfirm}
      >
        <div className="records-due-confirm">
          <p>
            将把当前卡片库中全部已到期的 <strong>共 {dueBuilt?.totalQuestions ?? 0} 题</strong> 下发为家庭任务，归属当前学习档案。全部已到期可能题量较大，请确认后再下发。
          </p>
          {dueConfirmError && (
            <p className="records-due-confirm-error" role="alert">
              {dueConfirmError}
            </p>
          )}
          <div className="records-due-confirm-actions">
            <button type="button" className="records-practice-btn" disabled={dueBusy} onClick={closeDueConfirm}>
              取消
            </button>
            <button
              type="button"
              className="records-practice-btn records-dispatch-btn"
              disabled={dueBusy || !dueBuilt}
              onClick={() => {
                void (async () => {
                  const error = await onDispatchAssignment("due", duePairs);
                  if (error) {
                    setDueConfirmError(error);
                  } else {
                    setDueConfirmOpen(false);
                    setDueConfirmError(null);
                  }
                })();
              }}
            >
              {dueBusy ? "正在下发…" : "确认下发"}
            </button>
          </div>
        </div>
      </ModalDialog>
    </>
  );
}

function RecordsPagination({
  label,
  page,
  pages,
  onPage,
}: {
  label: string;
  page: number;
  pages: number;
  onPage: (page: number) => void;
}) {
  if (pages <= 1) return null;
  return (
    <nav className="records-pagination" aria-label={label}>
      <button type="button" disabled={page === 1} onClick={() => onPage(page - 1)}>
        上一页
      </button>
      <span>第 {page} / {pages} 页</span>
      <button type="button" disabled={page === pages} onClick={() => onPage(page + 1)}>
        下一页
      </button>
    </nav>
  );
}
