import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ClipboardList, FileBarChart2, Play, Plus, RefreshCw, RotateCcw } from "lucide-react";
import { api, post } from "./db";
import { DailyReviewCard } from "./DailyReviewCard";
import { readKeySound, type KeySound } from "./keySounds";
import { ModalDialog } from "./ModalDialog";
import type { PracticeResult, PracticeRun } from "./paperPracticeTypes";
import { player } from "./player";
import { playRecording } from "./playRecording";
import { isExamLocked, isMainExamSessionLocked } from "./assignmentLock";
import {
  assignmentScopeConflict,
  type AssignmentCreateScope,
} from "./assignmentCreateScope";
import { createAssignmentCreateRequestTracker } from "./assignmentCreateRequest";
import { PracticeQuestion } from "./PracticeQuestion";
import {
  practiceModeNames,
  practiceModes,
  resultLabels,
  type PracticeMode,
  type QuestionAnswer,
} from "./practiceQuestionModel";
import { TypingWord } from "./TypingPractice";
import type { CourseCatalogResponse } from "./CourseCatalogPage";
import type {
  Assignment,
  AssignmentReport,
  AssignmentStatus,
  Collection,
  Learner,
  SessionMode,
  Speed,
} from "./types";
import "./paper-practice.css";
import "./assignments.css";

const STATUS_LABELS: Record<AssignmentStatus, string> = {
  pending: "未开始",
  in_progress: "进行中",
  completed: "已完成",
  overdue: "已逾期",
  withdrawn: "已撤回",
};

function StatusBadge({ status }: { status: AssignmentStatus }) {
  return (
    <span className={`badge status-badge is-${status}`}>
      {STATUS_LABELS[status] || status}
    </span>
  );
}

export function AssignmentsPage({
  sessionMode,
  learners,
  activeLearnerId,
  activeLearnerName,
  collections,
  speed,
  favoriteIds,
  onToggleFavorite,
  onSaved,
  onError,
  onExamLockChange,
  onLearnNew,
  onPracticeSessionChange,
  initialCreateCollectionId,
  initialCreateNonce,
}: {
  sessionMode: SessionMode;
  learners: Learner[];
  activeLearnerId: string;
  activeLearnerName?: string;
  collections: Collection[];
  speed: Speed;
  /** 当前档案收藏集合与切换回调（任务题卡星形用）；未传时不渲染。 */
  favoriteIds?: ReadonlySet<string>;
  onToggleFavorite?: (cardId: string) => void;
  onSaved: () => Promise<void>;
  onError: (message: string) => void;
  onExamLockChange?: (locked: boolean) => void;
  // R07：今日复习空状态的学新词入口，仅学生今日页传入。
  onLearnNew?: () => void;
  // 练习会话进行中回调（提升到 App 供专注模式隐藏学生导航；只报状态，不卸载本页）。
  onPracticeSessionChange?: (active: boolean) => void;
  // 教材管理页「布置」快捷入口：nonce 变化时打开布置弹窗并预填该卡片库（仅家长页触发）。
  initialCreateCollectionId?: string;
  initialCreateNonce?: number;
}) {
  const isParent = sessionMode === "parent";
  const [assignments, setAssignments] = useState<Assignment[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [reviewRefreshKey, setReviewRefreshKey] = useState(0);
  const [reviewSessionActive, setReviewSessionActive] = useState(false);

  // 正在作答的家庭任务 run
  const [activeSession, setActiveSession] = useState<{
    assignment: Assignment;
    run: PracticeRun;
    autoplay?: Promise<boolean>;
  }>();
  const activeRunRef = useRef<PracticeRun>();
  const retryRequestRef = useRef<string>();
  // 创建意图 requestId：失败重试同指纹复用、字段变更重生成（策略见 assignmentCreateRequest）。
  const createRequestTrackerRef = useRef<ReturnType<typeof createAssignmentCreateRequestTracker>>(undefined);
  createRequestTrackerRef.current ??= createAssignmentCreateRequestTracker();
  const sound: KeySound = readKeySound();

  // 家长报告弹窗状态
  const [reportAssignment, setReportAssignment] = useState<Assignment>();
  const [reports, setReports] = useState<Record<string, AssignmentReport>>({});
  const [reportLoadingId, setReportLoadingId] = useState("");

  // 任务作答结果弹窗状态
  const [resultModal, setResultModal] = useState<{
    assignment: Assignment;
    run?: PracticeRun;
  }>();
  const [resultLoadingId, setResultLoadingId] = useState("");

  // 家长布置任务表单状态
  const [showCreate, setShowCreate] = useState(false);
  const [catalog, setCatalog] = useState<CourseCatalogResponse>();
  const [selectedCourseId, setSelectedCourseId] = useState("");
  const [selectedSectionId, setSelectedSectionId] = useState("");
  const [selectedCollectionIds, setSelectedCollectionIds] = useState<string[]>([]);
  const [selectedLearnerIds, setSelectedLearnerIds] = useState<string[]>([]);
  const [title, setTitle] = useState("");
  const [dueAt, setDueAt] = useState("");
  const [examMode, setExamMode] = useState(false);
  const [createScope, setCreateScope] = useState<AssignmentCreateScope>("all");
  const [statusFilter, setStatusFilter] = useState<"todo" | "pending" | "in_progress" | "completed" | "withdrawn" | "all">("todo");
  const [pageNum, setPageNum] = useState(1);
  const [pageSize, setPageSize] = useState(() => (typeof window !== "undefined" && window.innerWidth >= 900 ? 4 : 2));
  const [counts, setCounts] = useState<Record<PracticeMode, number>>({
    translate: 5,
    "en-to-zh": 5,
    dictation: 0,
    cloze: 0,
    order: 0,
    "word-order": 0,
    typing: 0,
  });

  // 「布置」快捷入口预填：nonce 触发打开弹窗并勾选目标卡片库；目录到达后再补齐教材/册次筛选，
  // 两步都只改本地表单状态，不改变创建提交口径。
  const prefillCollectionRef = useRef<string | undefined>(undefined);
  const lastPrefillNonceRef = useRef(0);
  useEffect(() => {
    if (!initialCreateNonce || initialCreateNonce === lastPrefillNonceRef.current) return;
    lastPrefillNonceRef.current = initialCreateNonce;
    if (!initialCreateCollectionId || sessionMode !== "parent") return;
    prefillCollectionRef.current = initialCreateCollectionId;
    setShowCreate(true);
    setSelectedCollectionIds([initialCreateCollectionId]);
  }, [initialCreateNonce, initialCreateCollectionId, sessionMode]);
  useEffect(() => {
    const collectionId = prefillCollectionRef.current;
    if (!collectionId || !catalog) return;
    for (const course of catalog.courses) {
      const section = course.sections.find((item) =>
        item.collections.some((unit) => unit.id === collectionId),
      );
      if (section) {
        setSelectedCourseId(course.id);
        setSelectedSectionId(section.id);
        break;
      }
    }
    prefillCollectionRef.current = undefined;
  }, [catalog]);

  const activeLearners = useMemo(
    () => learners.filter((item) => !item.archived),
    [learners],
  );
  // 多孩子 + due/mistakes 时禁止提交并在表单内明确提示（与服务端 400 文案一致）。
  const createScopeConflict = assignmentScopeConflict(createScope, selectedLearnerIds);
  const activeCollections = useMemo(
    () => collections.filter((item) => !item.deleted && !item.archived),
    [collections],
  );

  // 任务列表加载成功标记（按档案记录）：首次成功前不向 App 报告锁状态，避免空数组误解除锁；
  // 加载失败时保留已确认档案的状态（不报告），由 App 保留最后确认状态并提示重试。
  const [assignmentsLoadedFor, setAssignmentsLoadedFor] = useState<string | null>(null);
  const loadSeqRef = useRef(0);
  const loadAssignments = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    const learnerAtLoad = activeLearnerId;
    setLoading(true);
    try {
      const res = await api<{ items: Assignment[] }>("/assignments");
      if (seq !== loadSeqRef.current) return;
      setAssignments(res.items ?? []);
      setAssignmentsLoadedFor(learnerAtLoad);
      setReviewRefreshKey((k) => k + 1);
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      if (seq === loadSeqRef.current) setLoading(false);
    }
  }, [onError, activeLearnerId]);

  useEffect(() => {
    setResultModal(undefined);
    setReviewSessionActive(false);
    void loadAssignments();
  }, [loadAssignments, activeLearnerId, sessionMode]);

  useEffect(() => {
    if (!isParent || !showCreate) return;
    void api<CourseCatalogResponse>("/course-catalog")
      .then((res) => setCatalog(res))
      .catch(() => {});
  }, [isParent, showCreate]);

  useEffect(() => () => player.stop(), []);

  useEffect(() => {
    const onResize = () => {
      setPageSize(window.innerWidth >= 900 ? 4 : 2);
    };
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  const hasInProgressAssignment = useMemo(
    () => !isParent && isExamLocked(assignments, activeLearnerId),
    [isParent, assignments, activeLearnerId],
  );

  const isRunningMain = isMainExamSessionLocked(activeSession);

  useEffect(() => {
    if (isParent) {
      onExamLockChange?.(false);
      return;
    }
    if (assignmentsLoadedFor === null || assignmentsLoadedFor !== activeLearnerId) return;
    onExamLockChange?.(hasInProgressAssignment || isRunningMain);
  }, [isParent, assignmentsLoadedFor, activeLearnerId, hasInProgressAssignment, isRunningMain, onExamLockChange]);

  // 练习会话（作业作答进行中，或今日复习连刷中）提升到 App：专注仅隐藏导航，
  // 本页子树保持挂载、会话不丢；进入小结（无待答题目）或退出会话后回调 false 恢复导航。
  const practiceSessionActive = Boolean(activeSession?.run.question) || reviewSessionActive;
  const onPracticeSessionChangeRef = useRef(onPracticeSessionChange);
  onPracticeSessionChangeRef.current = onPracticeSessionChange;
  useEffect(() => {
    onPracticeSessionChangeRef.current?.(practiceSessionActive);
  }, [practiceSessionActive]);
  useEffect(
    () => () => {
      onPracticeSessionChangeRef.current?.(false);
    },
    [],
  );

  // 表单关闭视为新创建意图：重置后下一次提交重新生成 requestId（成功路径也会走到这里）。
  useEffect(() => {
    if (!showCreate) createRequestTrackerRef.current?.reset();
  }, [showCreate]);

  const openRun = (assignment: Assignment, run: PracticeRun) => {
    player.stop();
    setResultModal(undefined);
    const question = run.question;
    const autoplay =
      question?.audioText &&
      (question.mode === "typing" || question.mode === "dictation")
        ? playRecording(question.audioText, speed, "practice")
        : undefined;
    activeRunRef.current = run;
    setActiveSession({ assignment, run, autoplay });
  };

  const startOrResume = async (assignment: Assignment) => {
    if (busy) return;
    setBusy(true);
    try {
      const res = await post<{ assignment: Assignment; run: PracticeRun }>(
        "/assignments/" + encodeURIComponent(assignment.id) + "/start",
        {},
      );
      openRun(res.assignment, res.run);
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const openResult = async (assignment: Assignment) => {
    if (busy) return;
    setResultModal({ assignment });
    setResultLoadingId(assignment.id);
    setBusy(true);
    try {
      const res = await post<{ assignment: Assignment; run: PracticeRun }>(
        "/assignments/" + encodeURIComponent(assignment.id) + "/start",
        {},
      );
      if (res.run.question) {
        openRun(res.assignment, res.run);
        return;
      }
      setResultModal({ assignment: res.assignment, run: res.run });
    } catch (err) {
      setResultModal(undefined);
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setResultLoadingId("");
      setBusy(false);
    }
  };

  const retryRun = async (assignment: Assignment, runId: string) => {
    if (busy) return;
    setBusy(true);
    retryRequestRef.current ??= crypto.randomUUID();
    try {
      const nextRun = await post<PracticeRun>(
        "/practice-runs/" + encodeURIComponent(runId) + "/retry",
        { requestId: retryRequestRef.current },
      );
      retryRequestRef.current = undefined;
      openRun(assignment, nextRun);
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const withdrawAssignment = async (assignment: Assignment) => {
    if (busy || !window.confirm(`确定撤回任务“${assignment.title}”吗？撤回后未完成的孩子将无法继续作答。`)) return;
    setBusy(true);
    try {
      await post("/assignments/" + encodeURIComponent(assignment.id) + "/withdraw", {});
      await loadAssignments();
      if (reportAssignment?.id === assignment.id) {
        const rep = await api<AssignmentReport>(
          "/assignments/" + encodeURIComponent(assignment.id) + "/report",
        );
        setReports((prev) => ({ ...prev, [assignment.id]: rep }));
      }
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const openReport = async (assignment: Assignment) => {
    setReportAssignment(assignment);
    setReportLoadingId(assignment.id);
    try {
      const rep = await api<AssignmentReport>(
        "/assignments/" + encodeURIComponent(assignment.id) + "/report",
      );
      setReports((prev) => ({ ...prev, [assignment.id]: rep }));
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setReportLoadingId("");
    }
  };

  const createAssignment = async (e: React.FormEvent) => {
    e.preventDefault();
    if (busy) return;
    const totalCount = Object.values(counts).reduce((sum, n) => sum + (Number(n) || 0), 0);
    if (selectedCollectionIds.length === 0) {
      onError("请至少选择一个单元或卡片库");
      return;
    }
    if (selectedLearnerIds.length === 0) {
      onError("请至少选择一个学习档案");
      return;
    }
    if (createScopeConflict) {
      onError(createScopeConflict);
      return;
    }
    if (totalCount <= 0) {
      onError("请至少配置 1 道题");
      return;
    }
    const cleanCounts: Record<string, number> = {};
    for (const [k, v] of Object.entries(counts)) {
      if (v > 0) cleanCounts[k] = v;
    }
    // 指纹覆盖全部 payload 字段（requestId 除外）：同指纹失败重试复用同一 ID 命中服务端幂等；
    // 任一字段改动后指纹变化，跟踪器重新生成，避免新 payload 误送旧 ID 触发同键冲突。
    const payload = {
      title: title.trim() || undefined,
      courseSectionId: selectedSectionId || undefined,
      collectionIds: selectedCollectionIds,
      learnerIds: selectedLearnerIds,
      dueAt: dueAt ? new Date(dueAt).toISOString() : undefined,
      examMode,
      scope: createScope,
      counts: cleanCounts,
    };
    const requestId = createRequestTrackerRef.current?.idFor(JSON.stringify(payload)) ?? crypto.randomUUID();
    setBusy(true);
    try {
      await post<Assignment>("/assignments", { ...payload, requestId });
      createRequestTrackerRef.current?.reset();
      setShowCreate(false);
      setTitle("");
      setDueAt("");
      setExamMode(false);
      setCreateScope("all");
      setSelectedCollectionIds([]);
      await loadAssignments();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const assignmentEntries = useMemo(() => {
    return assignments
      .map((assignment) => {
        const myTarget = assignment.targets.find((t) => t.learnerId === activeLearnerId);
        const displayStatus: AssignmentStatus =
          !isParent && myTarget ? myTarget.status : assignment.status;
        return { assignment, myTarget, displayStatus };
      })
      .filter(({ assignment, displayStatus }) =>
        isParent ? true : !assignment.withdrawn && displayStatus !== "withdrawn",
      );
  }, [assignments, activeLearnerId, isParent]);

  useEffect(() => {
    if (!isParent) {
      setReportAssignment(undefined);
    }
    if (!isParent && statusFilter === "withdrawn") {
      setStatusFilter("todo");
      setPageNum(1);
    }
  }, [isParent, statusFilter]);

  const filterCounts = useMemo(() => {
    const countsByFilter = {
      todo: 0,
      pending: 0,
      in_progress: 0,
      completed: 0,
      withdrawn: 0,
      all: assignmentEntries.length,
    };
    for (const entry of assignmentEntries) {
      if (
        entry.displayStatus === "pending" ||
        entry.displayStatus === "in_progress" ||
        entry.displayStatus === "overdue"
      ) {
        countsByFilter.todo++;
      }
      if (entry.displayStatus === "pending") countsByFilter.pending++;
      if (entry.displayStatus === "in_progress") countsByFilter.in_progress++;
      if (entry.displayStatus === "completed") countsByFilter.completed++;
      if (entry.displayStatus === "withdrawn") countsByFilter.withdrawn++;
    }
    return countsByFilter;
  }, [assignmentEntries]);

  const filteredEntries = useMemo(() => {
    return assignmentEntries.filter(({ displayStatus }) => {
      if (statusFilter === "all") return true;
      if (statusFilter === "todo") {
        return (
          displayStatus === "pending" ||
          displayStatus === "in_progress" ||
          displayStatus === "overdue"
        );
      }
      return displayStatus === statusFilter;
    });
  }, [assignmentEntries, statusFilter]);

  // 若正在作答，渲染作答界面
  if (activeSession) {
    const { assignment, run, autoplay } = activeSession;
    return (
      <div className="assignments-run-view">
        <div className="paper-session-heading">
          <div>
            <h2>{assignment.title}</h2>
            <small className="muted">
              {assignment.collectionNames.join(" / ") || run.collectionName}
              {run.retryOf && " · 错题重练"}
            </small>
          </div>
          <button
            type="button"
            onClick={() => {
              player.stop();
              activeRunRef.current = undefined;
              retryRequestRef.current = undefined;
              setActiveSession(undefined);
              void loadAssignments();
            }}
          >
            返回任务列表
          </button>
        </div>
        {run.question ? (
          <AssignmentRunQuestion
            key={run.id + ":" + run.answered}
            run={run}
            speed={speed}
            sound={sound}
            autoplay={autoplay}
            allowReveal={!assignment.examMode}
            favoriteIds={favoriteIds}
            onToggleFavorite={onToggleFavorite}
            onError={onError}
            onSaved={async () => {
              setReviewRefreshKey((k) => k + 1);
              await onSaved();
            }}
            onNext={(nextRun) => {
              if (activeRunRef.current === run) {
                openRun(assignment, nextRun);
                if (!nextRun.question) {
                  void loadAssignments();
                }
              }
            }}
          />
        ) : (
          <AssignmentRunSummary
            run={run}
            busy={busy}
            onRetry={() => void retryRun(assignment, run.id)}
          />
        )}
      </div>
    );
  }

  const currentCourse = catalog?.courses.find((c) => c.id === selectedCourseId);
  const currentSection = currentCourse?.sections.find((s) => s.id === selectedSectionId);
  const unitOptions: Collection[] = currentSection
    ? currentSection.collections
    : activeCollections;

  const totalPages = Math.max(1, Math.ceil(filteredEntries.length / pageSize));
  const currentPage = Math.min(pageNum, totalPages);
  const pagedEntries = filteredEntries.slice(
    (currentPage - 1) * pageSize,
    currentPage * pageSize,
  );

  const currentLearnerName =
    activeLearnerName ??
    learners.find((item) => item.id === activeLearnerId)?.name;

  return (
    <div className="assignments-page">
      <DailyReviewCard
        activeLearnerId={activeLearnerId}
        activeLearnerName={currentLearnerName}
        speed={speed}
        sound={sound}
        refreshKey={reviewRefreshKey}
        favoriteIds={favoriteIds}
        onToggleFavorite={onToggleFavorite}
        onSaved={onSaved}
        onError={onError}
        onSessionChange={setReviewSessionActive}
        onLearnNew={onLearnNew}
      />
      {!reviewSessionActive && (
        <>
      <section className="panel assignments-header-panel" id="assignments-panel">
        <div className="section-head">
          <h2>
            <ClipboardList size={20} aria-hidden="true" />{" "}
            {isParent ? "家庭任务与完成报告" : "我的学习任务"}
          </h2>
          <div className="actions">
            {isParent && (
              <button
                type="button"
                className="primary"
                disabled={busy}
                onClick={() => {
                  setShowCreate((v) => !v);
                  if (selectedLearnerIds.length === 0 && activeLearners.length > 0) {
                    const children = activeLearners.filter((l) => l.roleType === "child");
                    setSelectedLearnerIds(
                      (children.length > 0 ? children : activeLearners).map((l) => l.id),
                    );
                  }
                }}
              >
                <Plus size={15} aria-hidden="true" /> 布置新任务
              </button>
            )}
            <button
              type="button"
              className="assignment-refresh-btn"
              disabled={busy || loading}
              aria-label="刷新列表"
              title="刷新列表"
              onClick={() => void loadAssignments()}
            >
              <RefreshCw size={16} className={loading ? "spin" : undefined} aria-hidden="true" />
            </button>
          </div>
        </div>
        <div className="assignment-filter-bar" role="group" aria-label="按任务状态筛选">
          {(
            [
              ["todo", "待完成"],
              ["pending", "未开始"],
              ["in_progress", "进行中"],
              ["completed", "已完成"],
              ...(isParent ? ([["withdrawn", "已撤回"]] as const) : []),
              ["all", "全部"],
            ] as const
          ).map(([key, label]) => (
            <button
              key={key}
              type="button"
              className={`assignment-filter-chip${statusFilter === key ? " is-active" : ""}`}
              aria-pressed={statusFilter === key}
              onClick={() => {
                setStatusFilter(key);
                setPageNum(1);
              }}
            >
              <span>{label}</span>
              <small>{filterCounts[key]}</small>
            </button>
          ))}
        </div>

        {isParent && showCreate && (
          <form className="inline-editor-form assignment-create-form" onSubmit={createAssignment}>
            <h3>布置家庭练习任务</h3>
            <div className="form-grid">
              <label>
                任务标题（留空自动生成）
                <input
                  maxLength={80}
                  placeholder="如：三年级上册 Unit 1-2 周末巩固"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                />
              </label>
              <label>
                截止时间（可选）
                <input
                  type="datetime-local"
                  value={dueAt}
                  onChange={(e) => setDueAt(e.target.value)}
                />
              </label>
              <label>
                出题范围
                <select
                  value={createScope}
                  onChange={(e) => setCreateScope(e.target.value as AssignmentCreateScope)}
                >
                  <option value="all">全部卡片库</option>
                  <option value="due">到期词</option>
                  <option value="mistakes">错题</option>
                </select>
              </label>
            </div>
            {createScopeConflict && (
              <p className="muted" role="alert">
                {createScopeConflict}：请只保留一位学习档案后提交。
              </p>
            )}
            <label className="assignment-exam-toggle">
              <input
                type="checkbox"
                checked={examMode}
                onChange={(e) => setExamMode(e.target.checked)}
              />
              <span>测验模式（禁止查看答案，作答中锁定学习页面）</span>
            </label>

            {catalog && catalog.courses.length > 0 && (
              <div className="form-grid">
                <label>
                  按教材筛选
                  <select
                    value={selectedCourseId}
                    onChange={(e) => {
                      setSelectedCourseId(e.target.value);
                      setSelectedSectionId("");
                      setSelectedCollectionIds([]);
                    }}
                  >
                    <option value="">全部卡片库（不限教材）</option>
                    {catalog.courses.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name}
                      </option>
                    ))}
                  </select>
                </label>
                {currentCourse && (
                  <label>
                    选择册次
                    <select
                      value={selectedSectionId}
                      onChange={(e) => {
                        const secId = e.target.value;
                        setSelectedSectionId(secId);
                        const sec = currentCourse.sections.find((s) => s.id === secId);
                        setSelectedCollectionIds(sec ? sec.collections.map((u) => u.id) : []);
                      }}
                    >
                      <option value="">请选择册次</option>
                      {currentCourse.sections.map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.name}（{s.collections.length} 单元）
                        </option>
                      ))}
                    </select>
                  </label>
                )}
              </div>
            )}

            <fieldset className="checkbox-group">
              <legend>选择单元 / 卡片库（已选 {selectedCollectionIds.length} 个）</legend>
              <div className="checkbox-grid">
                {unitOptions.map((col) => {
                  const checked = selectedCollectionIds.includes(col.id);
                  return (
                    <label key={col.id} className="checkbox-chip">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={(e) =>
                          setSelectedCollectionIds((prev) =>
                            e.target.checked
                              ? [...prev, col.id]
                              : prev.filter((id) => id !== col.id),
                          )
                        }
                      />
                      <span>
                        {col.unitCode ? `${col.unitCode} · ` : ""}
                        {col.name}
                      </span>
                    </label>
                  );
                })}
              </div>
            </fieldset>

            <fieldset className="checkbox-group">
              <legend>布置给学习档案（已选 {selectedLearnerIds.length} 人）</legend>
              <div className="checkbox-grid">
                {activeLearners.map((learner) => {
                  const checked = selectedLearnerIds.includes(learner.id);
                  return (
                    <label key={learner.id} className="checkbox-chip">
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={(e) =>
                          setSelectedLearnerIds((prev) =>
                            e.target.checked
                              ? [...prev, learner.id]
                              : prev.filter((id) => id !== learner.id),
                          )
                        }
                      />
                      <span
                        className="learner-dot"
                        style={{ background: learner.avatarOrColor || "#4f46e5" }}
                        aria-hidden="true"
                      />
                      <span>{learner.name}</span>
                    </label>
                  );
                })}
              </div>
            </fieldset>

            <fieldset className="checkbox-group">
              <legend>题型与题量配置</legend>
              <div className="mode-count-grid">
                {practiceModes.map((mode) => (
                  <label key={mode}>
                    <span>{practiceModeNames[mode]}</span>
                    <input
                      type="number"
                      min={0}
                      max={100}
                      value={counts[mode]}
                      onChange={(e) =>
                        setCounts((prev) => ({
                          ...prev,
                          [mode]: Math.max(0, Number(e.target.value) || 0),
                        }))
                      }
                    />
                  </label>
                ))}
              </div>
            </fieldset>

            <div className="actions">
              <button type="submit" className="primary" disabled={busy || Boolean(createScopeConflict)}>
                {busy ? "正在布置…" : "确认布置任务"}
              </button>
              <button type="button" disabled={busy} onClick={() => setShowCreate(false)}>
                取消
              </button>
            </div>
          </form>
        )}
      </section>

      {loading && assignments.length === 0 ? (
        <div className="panel" role="status">
          正在加载任务列表…
        </div>
      ) : assignments.length === 0 ? (
        <div className="panel">
          <p className="muted">
            {isParent
              ? "还没有布置过家庭任务。点击上方“布置新任务”即可开始。"
              : "目前没有待完成的任务，可以去“学习”或“练习”自主巩固。"}
          </p>
        </div>
      ) : filteredEntries.length === 0 ? (
        <div className="panel">
          <p className="muted">当前分组下暂无任务，可切换上方状态标签查看。</p>
        </div>
      ) : (
        <>
          <div className="assignment-list">
            {pagedEntries.map(({ assignment, myTarget, displayStatus }) => {
              const canStart =
                Boolean(myTarget) &&
                !assignment.withdrawn &&
                myTarget?.status !== "withdrawn";
              const canWithdraw =
                !assignment.withdrawn &&
                displayStatus !== "in_progress" &&
                displayStatus !== "completed";

              return (
                <article className={`panel assignment-card is-${displayStatus}`} key={assignment.id}>
                <div className="section-head">
                  <div>
                    <div className="assignment-title-row">
                      <h3>{assignment.title}</h3>
                      <StatusBadge status={displayStatus} />
                      {assignment.examMode && <span className="badge">测验模式</span>}
                    </div>
                    <p className="muted">
                      范围：{assignment.collectionNames.join(" / ") || "自定义卡片库"} · 共{" "}
                      {assignment.totalQuestions} 题
                      {assignment.dueAt &&
                        ` · 截止 ${new Date(assignment.dueAt).toLocaleString()}`}
                    </p>
                  </div>
                  <div className="actions">
                    {canStart && myTarget && (
                      <button
                        type="button"
                        className="primary"
                        disabled={busy}
                        onClick={() =>
                          void (myTarget.status === "completed"
                            ? openResult(assignment)
                            : startOrResume(assignment))
                        }
                      >
                        <Play size={14} aria-hidden="true" />{" "}
                        {myTarget.status === "completed"
                          ? "查看结果"
                          : myTarget.status === "in_progress"
                            ? "继续作答"
                            : "开始作答"}
                      </button>
                    )}
                    {isParent && (
                      <>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => void openReport(assignment)}
                        >
                          <FileBarChart2 size={14} aria-hidden="true" /> 查看报告
                        </button>
                        {canWithdraw && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void withdrawAssignment(assignment)}
                          >
                            <RotateCcw size={14} aria-hidden="true" /> 撤回
                          </button>
                        )}
                      </>
                    )}
                  </div>
                </div>

                <div className="assignment-targets-strip">
                  {assignment.targets.map((target) => (
                    <div className="target-pill" key={target.id}>
                      <span
                        className="learner-dot"
                        style={{ background: target.avatarOrColor || "#4f46e5" }}
                        aria-hidden="true"
                      />
                      <b>{target.learnerName}</b>
                      <StatusBadge status={target.status} />
                      <small>
                        {target.answeredCount}/{target.totalQuestions} 题
                        {target.answeredCount > 0 && (target.metrics?.independentAccuracy === null
                          ? " · 暂无可判定成绩"
                          : ` · 正确率 ${target.accuracy}%`)}
                      </small>
                    </div>
                  ))}
                </div>
              </article>
              );
            })}
          </div>
          {totalPages > 1 && (
            <div className="assignment-pagination" role="navigation" aria-label="任务分页">
              <button
                type="button"
                disabled={currentPage <= 1}
                onClick={() => setPageNum((p) => Math.max(1, p - 1))}
              >
                上一页
              </button>
              <span className="muted">
                第 {currentPage} / {totalPages} 页（共 {filteredEntries.length} 项）
              </span>
              <button
                type="button"
                disabled={currentPage >= totalPages}
                onClick={() => setPageNum((p) => Math.min(totalPages, p + 1))}
              >
                下一页
              </button>
            </div>
          )}
        </>
      )}

      <ModalDialog
        open={isParent && Boolean(reportAssignment)}
        title={reportAssignment ? `${reportAssignment.title} · 任务报告` : "任务报告"}
        wide
        onClose={() => setReportAssignment(undefined)}
      >
        {reportAssignment && (() => {
          const activeReport = reports[reportAssignment.id];
          return (
            <div className="assignment-report-panel is-modal">
              {reportLoadingId === reportAssignment.id && !activeReport ? (
                <p role="status">正在加载任务报告…</p>
              ) : activeReport ? (
                <>
                  <div className="stats report-stats">
                    <div className="panel">
                      <b>
                        {activeReport.summary.completedCount}/{activeReport.summary.totalLearners}
                      </b>
                      <p>已完成人数</p>
                    </div>
                    <div className="panel">
                      <b>{activeReport.summary.averageIndependentAccuracy === null
                        ? "暂无可判定成绩"
                        : `${activeReport.summary.averageIndependentAccuracy ?? activeReport.summary.averageAccuracy}%`}</b>
                      <p>平均正确率</p>
                    </div>
                    <div className="panel">
                      <b>{activeReport.summary.inProgressCount}</b>
                      <p>进行中</p>
                    </div>
                    <div className="panel">
                      <b>{activeReport.summary.overdueCount}</b>
                      <p>已逾期</p>
                    </div>
                  </div>

                  <div className="report-learners">
                    {activeReport.learners.map((item) => (
                      <div className="report-learner-card" key={item.learnerId}>
                        <div className="section-head">
                          <div>
                            <strong>{item.learnerName}</strong>{" "}
                            <StatusBadge status={item.status} />
                          </div>
                          <small className="muted">
                            进度 {item.answeredCount}/{item.totalQuestions} · 正确{" "}
                            {item.correctCount} · {item.metrics?.independentAccuracy === null
                              ? "暂无可判定成绩"
                              : `正确率 ${item.accuracy}%`}
                            {item.retryCount > 0 && ` · 重练 ${item.retryCount} 次`}
                          </small>
                        </div>
                        {item.mistakes.length > 0 ? (
                          <details className="paper-review">
                            <summary>错题明细（{item.mistakes.length} 题）</summary>
                            <ol>
                              {item.mistakes.map((m) => (
                                <li key={`${item.learnerId}-${m.position}`}>
                                  <strong>{m.word}</strong>（{m.meaning}）
                                  <span className="badge">
                                    {practiceModeNames[m.mode]}
                                  </span>
                                  <p>
                                    作答：{m.answer || "（未填写）"} · 参考：
                                    {m.reference}
                                  </p>
                                </li>
                              ))}
                            </ol>
                          </details>
                        ) : (
                          item.answeredCount > 0 && (
                            <p className="muted">暂无错题，表现很棒。</p>
                          )
                        )}
                      </div>
                    ))}
                  </div>
                </>
              ) : null}
            </div>
          );
        })()}
      </ModalDialog>

      <ModalDialog
        open={Boolean(resultModal)}
        title={resultModal ? `${resultModal.assignment.title} · 作答结果` : "作答结果"}
        wide
        busy={busy && !resultModal?.run}
        onClose={() => setResultModal(undefined)}
      >
        {resultModal && (
          <div className="assignment-result-modal">
            {resultLoadingId === resultModal.assignment.id && !resultModal.run ? (
              <p role="status">正在加载作答结果…</p>
            ) : resultModal.run ? (
              <AssignmentRunSummary
                run={resultModal.run}
                busy={busy}
                inModal
                onRetry={() => void retryRun(resultModal.assignment, resultModal.run!.id)}
              />
            ) : null}
          </div>
        )}
      </ModalDialog>
        </>
      )}
    </div>
  );
}

function AssignmentRunQuestion({
  run,
  speed,
  sound,
  autoplay,
  allowReveal,
  favoriteIds,
  onToggleFavorite,
  onError,
  onSaved,
  onNext,
}: {
  run: PracticeRun;
  speed: Speed;
  sound: KeySound;
  autoplay?: Promise<boolean>;
  allowReveal: boolean;
  // 当前档案收藏（服务端题目带 cardId 时在题头右侧渲染星形；word 无可靠词面，aria 用通用文案）。
  favoriteIds?: ReadonlySet<string>;
  onToggleFavorite?: (cardId: string) => void;
  onError: (message: string) => void;
  onSaved: () => Promise<void>;
  onNext: (run: PracticeRun) => void;
}) {
  const question = run.question!;
  const next = useRef<PracticeRun>();
  const typingLock = useRef(false);
  const started = useRef(Date.now());
  const [busy, setBusy] = useState(false);

  const submit = async (answer: QuestionAnswer) => {
    const result = await post<PracticeResult>(
      "/practice-runs/" + encodeURIComponent(run.id) + "/answers",
      { ...answer, position: run.answered },
    );
    if (question.mode !== "typing") void onSaved().catch((err) => onError(String(err)));
    return result;
  };

  if (question.mode === "typing") {
    return (
      <TypingWord
        card={{
          word: question.heading,
          ipa: question.ipa ?? "",
          meaning: question.detail ?? "",
        }}
        submitLabel={run.answered + 1 === run.total ? "查看结果" : "下一题 →"}
        index={run.answered}
        total={run.total}
        speed={speed}
        sound={sound}
        busy={busy}
        onNext={async (answer) => {
          if (typingLock.current) return;
          typingLock.current = true;
          player.stop();
          setBusy(true);
          try {
            const result = await submit({
              answer,
              hint: false,
              revealed: false,
              replays: 0,
              durationMs: Date.now() - started.current,
            });
            onNext(result.run);
          } catch (err) {
            typingLock.current = false;
            onError(err instanceof Error ? err.message : String(err));
          } finally {
            setBusy(false);
          }
        }}
      />
    );
  }

  return (
    <PracticeQuestion
      question={question}
      speed={speed}
      sound={sound}
      autoplay={autoplay}
      favorite={onToggleFavorite && question.cardId ? { favorited: !!favoriteIds?.has(question.cardId), onToggle: onToggleFavorite } : undefined}
      allowReveal={allowReveal}
      allowHint={allowReveal}
      onError={onError}
      number={run.answered + 1}
      total={run.total}
      finishLabel="查看结果"
      onNext={() => {
        if (next.current) onNext(next.current);
      }}
      onSubmit={async (answer) => {
        const result = await submit(answer);
        if (result.feedback.result === "completed") {
          throw new Error("答题反馈无效，请返回任务列表后继续");
        }
        next.current = result.run;
        return { ...result.feedback, result: result.feedback.result };
      }}
    />
  );
}

function AssignmentRunSummary({
  run,
  busy,
  inModal = false,
  onRetry,
}: {
  run: PracticeRun;
  busy: boolean;
  inModal?: boolean;
  onRetry: () => void;
}) {
  const scores = run.scores ?? [];
  const correct = scores
    .filter((s) => s.mode !== "typing")
    .reduce((sum, s) => sum + s.correct, 0);
  const formal = scores
    .filter((s) => s.mode !== "typing")
    .reduce((sum, s) => sum + s.total, 0);
  const typing = scores.find((s) => s.mode === "typing");
  return (
    <section
      className={inModal ? "paper-summary is-modal" : "panel paper-summary"}
      aria-label="任务作答结果"
    >
      {!inModal && <h2>任务作答完成</h2>}
      <p>
        {formal > 0 && `独立答对 ${correct} / ${formal} 题。`}
        {typing && `打字拼写完成 ${typing.correct} / ${typing.total} 题。`}
      </p>
      <ul className="paper-scores">
        {scores.map((score) => (
          <li key={score.mode}>
            <span>{practiceModeNames[score.mode]}</span>
            <strong>
              {score.correct} / {score.total}
            </strong>
          </li>
        ))}
      </ul>
      {run.retry > 0 && (
        <button type="button" className="primary" disabled={busy} onClick={onRetry}>
          重练错题（{run.retry} 题）
        </button>
      )}
      <details className="paper-review">
        <summary>查看逐题记录</summary>
        <ol>
          {run.review?.map((item) => (
            <li key={item.position}>
              <strong>{item.feedback.english}</strong>
              <span className="badge">{practiceModeNames[item.mode]}</span>
              <small>
                {item.feedback.result === "completed"
                  ? "跟打完成"
                  : resultLabels[item.feedback.result]}
              </small>
              <p>
                你的答案：{item.answer || "（未填写）"} · 参考答案：
                {item.feedback.reference}
              </p>
            </li>
          ))}
        </ol>
      </details>
    </section>
  );
}
