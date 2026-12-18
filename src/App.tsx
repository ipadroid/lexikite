import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  BookOpen,
  BookMarked,
  ClipboardList,
  Headphones,
  Home,
  Pencil,
  BarChart3,
  Settings,
  RotateCw,
  Check,
  Keyboard,
  Sparkles,
  Zap,
  FileText,
  Languages,
  PenLine,
  Blocks,
  ListOrdered,
  ArrowLeft,
  ArrowRight,
} from "lucide-react";
import {
  all, api, APIError, captureScope, configureSession, count, invalidateScope, isCurrentScope,
  learnerID, post, StaleScopeError, type DataScope,
} from "./db";
import { discardLegacyPendingAttempts, discardSyncFailure, findActiveStudySession, LegacyPendingConfirmationRequired, listAttemptsForLearner, listEmptyLearnerPendingAttempts, rebaseToServerVersion, resolveLegacyPendingAttempts, saveAttempt, saveStudySession, sync, takeServerVersion, type SyncFailure } from "./repository";
import { legacyPendingSignature } from "./legacyPending";
import { defaultTabSync, sameScopeIdentity } from "./tabSync";
import { ModalDialog } from "./ModalDialog";
import { fetchDailyReviewToday, fetchReviewProgress } from "./reviewApi";
import { refreshMedia } from "./media";
import { AudioLibraryPage } from "./AudioLibraryPage";
import { player } from "./player";
import { playRecording } from "./playRecording";
import { currentGradingRuleVersion, eligible, gradeV2, modeNames, studyQueueWithProgress } from "./study";
import { countAttemptsToday } from "./localDate";
import { PracticeQuestion } from "./PracticeQuestion";
import { PaperPractice } from "./PaperPractice";
import { classicFeedback, classicPrompt, mixedModeForIndex, mixedPracticeRoundSize, practiceModeNames, practiceModes,
  type PracticeMode, type PracticeScope, type QuestionPrompt } from "./practiceQuestionModel";
import {
  defaultPracticeQueueLimit, limitPracticeQueue, summarizeSession, type PracticeOutcome,
} from "./features/practice/summary";
import { CardLibrary } from "./CardLibrary";
import { PublicLibrary } from "./PublicLibrary";
import { AccountSettings } from "./AccountSettings";
import { DailyPlanSettings, DAILY_SETTINGS_DEFAULTS, type DailyPlanSettingsValue } from "./DailyPlanSettings";
import { FamilyBackupPanel } from "./FamilyBackupPanel";
import { ThemeMenu } from "./ThemePicker";
import { CollectionManager } from "./CollectionManager";
import { UnitScopePicker } from "./UnitScopePicker";
import "./practice-landing.css";
import { StudyDeck } from "./StudyDeck";
import { StudyFocusDeck } from "./features/study/StudyFocusDeck";
import {
  createStudySession, createStudySessionEvent, pickNewWordIds,
  practiceCardIdsForSession, reconcileStudy, stepStudy,
  type StudySession,
} from "./features/study/session";
import { StudentToday } from "./features/today/StudentToday";
import { useCardFavorites } from "./features/favorites/useCardFavorites";
import { filterFavoritedCards } from "./features/favorites/cardFavoritesModel";
import { pendingAssignmentCount, todayPrimary } from "./features/today/studentTodayModel";
import { ParentShell } from "./app/ParentShell";
import { StudentShell } from "./app/StudentShell";
import {
  isStudentFocusSession,
  resolveStudentNavigation,
  studentInternalPage,
  studentPageForInternalPage,
  type StudentPage,
} from "./app/studentShellModel";
import {
  defaultPageForMode,
  parseAppPath,
  pathForPage,
  type AppRouteMode,
} from "./app/appRoutes";
import { StudentCatalog } from "./StudentCatalog";
import { StudentProgressView } from "./StudentProgressView";
import { SpeedSwitch } from "./SpeedSwitch";
import { TypingPractice } from "./TypingPractice";
import { LearningRecords } from "./LearningRecords";
import { LearnerManager, LearnerSwitcher, UnlockModal } from "./LearnerManager";
import { CourseCatalogPage } from "./CourseCatalogPage";
import { AssignmentsPage } from "./AssignmentsPage";
import { isExamLocked, type LockAssignment } from "./assignmentLock";
import { prepareKeySound, readKeySound, setKeySound, type KeySound } from "./keySounds";
import { cardsInCollection, sortCardsByEnglish } from "./collections";
import {
  readCollectionLabelFilter,
  writeCollectionLabelFilter,
  type CollectionLabelFilter,
} from "./collectionLabels";
import type {
  User,
  Collection,
  Attempt,
  Card,
  Learner,
  Mode,
  ReviewProgressResponse,
  SessionMode,
  Speed,
} from "./types";

const emptyAttempts: Attempt[] = [];
export default function App({ user, onUserUpdated }: { user: User; onUserUpdated?: (user: User) => void }) {
  const [allCards, setAllCards] = useState<Card[]>([]);
  const studyRoot = useRef<HTMLElement>(null);
  const [collections, setCollections] = useState<Collection[]>([]);
  const [selected, setSelected] = useState(
    () => localStorage.getItem("wordy-selected-collection-" + user.id) || "all",
  );
  const [labelFilter, setLabelFilter] = useState<CollectionLabelFilter>(
    () => readCollectionLabelFilter(user.id),
  );
  useEffect(() => {
    setLabelFilter(readCollectionLabelFilter(user.id));
  }, [user.id]);
  const updateLabelFilter = (next: CollectionLabelFilter) => {
    setLabelFilter(next);
    writeCollectionLabelFilter(user.id, next);
  };
  const [audioScope, setAudioScope] = useState("personal:all");
  const selectCollection = (id: string) => {
    setSelected(id);
    setIndex(0);
    player.stop();
    localStorage.setItem("wordy-selected-collection-" + user.id, id);
  };
  // URL 路由初始解析落点：App 只在登录后由 AuthGate 渲染（未登录深链时地址栏
  // 路径不变），故初值直接读 location.pathname 按 user.sessionMode 解析，登录后
  // 自然落到深链页、无首帧错页；考试锁此刻尚未确认（examLockKnown=false），初值
  // 不应用锁判定，确认锁定后由下方纠正 effect replace 回今日。
  const initialSessionMode: SessionMode = user.sessionMode === "student" ? "student" : "parent";
  const [page, setPage] = useState(() => parseAppPath(window.location.pathname, initialSessionMode).page);
  const pageRef = useRef(page);
  const sessionModeRef = useRef<AppRouteMode>(initialSessionMode);
  const routeExamLockedRef = useRef(false);
  /**
   * 统一导航入口（R14 URL 路由）：全部页面切换只经此处，裸 setPage 仅此内部使用。
   * - 用户主动切换（默认）：pushState；程序纠正（模式切换/守卫拦截/非法页回落）：replaceState。
   * - 目标页不属于当前模式 → 回落该模式默认页并 replace 纠正地址。
   * - 学生且已确认考试锁定时非「任务」一律拦回任务并 replace；按钮导航另有
   *   effectiveExamLocked（含状态未知）守卫在 navigateStudent 等调用点先行拦截。
   * - options.mode 供模式刚切换、state 尚未重渲染的合法化调用点显式指定新模式。
   * 「返回今日/返回学习记录」等返回类按钮同为显式导航走本入口 push（不调用
   * history.back()：深链直达时无应用内历史，back() 会退出应用或行为不可预期）。
   */
  const navigate = useCallback((targetPage: string, options?: { replace?: boolean; mode?: AppRouteMode }) => {
    const mode = options?.mode ?? sessionModeRef.current;
    let resolvedPage = targetPage;
    let replace = options?.replace === true;
    let path = pathForPage(resolvedPage, mode);
    if (!path) {
      resolvedPage = defaultPageForMode(mode);
      path = pathForPage(resolvedPage, mode) as string;
      replace = true;
    }
    if (mode === "student" && routeExamLockedRef.current && resolvedPage !== "任务") {
      resolvedPage = "任务";
      path = pathForPage(resolvedPage, mode) as string;
      replace = true;
    }
    if (window.location.pathname !== path) {
      if (replace) window.history.replaceState(null, "", path);
      else window.history.pushState(null, "", path);
    } else if (pageRef.current === resolvedPage) {
      return;
    }
    pageRef.current = resolvedPage;
    setPage(resolvedPage);
  }, []);
  /**
   * 模式切换后的页面合法化（程序纠正，一律 replace 不留脏历史项），口径沿用既有
   * loadLearners/switchLearner/unlockParentMode 三处：学生侧保留学生五页、其余
   * 回「任务」；家长侧仅「进度→学习记录」「学生教材→教材目录」，其余原样。
   */
  const legalizePageForMode = (nextMode: AppRouteMode) => {
    const currentPage = pageRef.current;
    const resolved =
      nextMode === "student"
        ? ["任务", "学习", "练习", "进度", "学生教材"].includes(currentPage)
          ? currentPage
          : "任务"
        : currentPage === "进度"
          ? "学习记录"
          : currentPage === "学生教材"
            ? "教材目录"
            : currentPage;
    sessionModeRef.current = nextMode;
    navigate(resolved, { replace: true, mode: nextMode });
  };
  const [recordPractice, setRecordPractice] = useState<{ cardId: string; learnerId: string; mode: Mode; returnPage: string }>();
  useEffect(() => {
    if (page !== "练习") {
      setRecordPractice(undefined);
      setSessionPractice(undefined);
    }
  }, [page]);
  // 防御：离开可能承载练习会话的页面后残留的专注状态必须恢复导航
  // （子组件正常卸载时也会回调 false，此处仅兜底）。
  useEffect(() => {
    if (page !== "练习" && page !== "任务") setPracticeSessionActive(false);
  }, [page]);
  const [attemptSnapshot, setAttemptSnapshot] = useState<{ learnerId: string; records: Attempt[] | null }>();
  const [learners, setLearners] = useState<Learner[]>([]);
  const [activeLearnerId, setActiveLearnerId] = useState(user.activeLearnerId || "");
  // 当前档案的每日新词个数（家长按档案设置，未配置默认 5）；学生入口读、家长设置页写。
  const [dailyNewWordCount, setDailyNewWordCount] = useState(DAILY_SETTINGS_DEFAULTS.newWordCount);
  // 学习页「只看收藏」筛选开关（仅本会话状态，不持久化、不跨设备）。
  const [onlyFavorites, setOnlyFavorites] = useState(false);
  const [sessionMode, setSessionMode] = useState<SessionMode>(initialSessionMode);
  const [switchingLearner, setSwitchingLearner] = useState(false);
  const [unlockOpen, setUnlockOpen] = useState(false);
  const [unlockBusy, setUnlockBusy] = useState(false);
  const [unlockError, setUnlockError] = useState("");
  const [examLocked, setExamLocked] = useState(false);
  // 锁状态是否已由服务端确认；未确认（含加载失败）时不误判为未考试。
  const [examLockKnown, setExamLockKnown] = useState(false);
  const [examLockFailed, setExamLockFailed] = useState(false);
  const [examLockRetry, setExamLockRetry] = useState(0);
  const examLockSeqRef = useRef(0);
  const handleExamLockChange = useCallback((locked: boolean) => {
    setExamLocked(locked);
    setExamLockKnown(true);
    setExamLockFailed(false);
  }, []);
  const effectiveExamLocked = sessionMode === "student" && (!examLockKnown || examLocked);
  // URL 纠正用的锁判定：只认已确认锁定。effectiveExamLocked 把「状态未知」也并入
  // 锁定（供按钮导航守卫从严拦截）；若 URL 纠正也用它，冷启动/刷新时的未知窗口
  // 会立刻把深链页 replace 成 /today 并销毁目标，未确认锁定即破坏刷新保持。
  // 确认锁定（known && locked）时二者一致，后退/深链同样拦回今日。
  const routeExamLocked = sessionMode === "student" && examLockKnown && examLocked;
  sessionModeRef.current = sessionMode;
  routeExamLockedRef.current = routeExamLocked;
  // R07 今日决策输入与学习会话状态（未就绪为 undefined，不得当作零）
  const [pendingAssignments, setPendingAssignments] = useState<number>();
  const [dueReviewCount, setDueReviewCount] = useState<number>();
  const [dueReviewFailed, setDueReviewFailed] = useState(false);
  const [todayRetryTick, setTodayRetryTick] = useState(0);
  const [localDataReady, setLocalDataReady] = useState(false);
  const [resumableSession, setResumableSession] = useState<StudySession>();
  const [sessionView, setSessionView] = useState<StudySession>();
  const [sessionSaving, setSessionSaving] = useState(false);
  const [sessionPractice, setSessionPractice] = useState<{ cardIds: string[]; learnerId: string }>();
  // 练习会话进行中（子组件回调提升）：专注模式据此隐藏学生导航，会话结束/小结后恢复。
  const [practiceSessionActive, setPracticeSessionActive] = useState(false);
  // 教材管理页单元卡「布置」预填信号：nonce 每次点击递增，AssignmentsPage 监听打开布置弹窗。
  const [assignPrefill, setAssignPrefill] = useState<{ collectionId: string; nonce: number }>();
  // 服务端家庭时区（今日计划响应给出）：今日完成计数按此时区日期计算，未知时回退浏览器本地时区。
  const [reviewTimezone, setReviewTimezone] = useState<string>();
  const sessionBusyRef = useRef(false);

  const [navigationOpen, setNavigationOpen] = useState(false);
  const navigationToggle = useRef<HTMLButtonElement>(null);
  const closeNavigation = () => {
    setNavigationOpen(false);
    navigationToggle.current?.focus();
  };
  const [notice, setNotice] = useState(""),
    [connection, setConnection] = useState("正在连接本地服务…"),
    [engine, setEngine] = useState("正在检查语音引擎…");
  const [speed, setSpeed] = useState<Speed>("normal"),
    [index, setIndex] = useState(0);
  // 当前档案卡片收藏（App 级按档案加载，切换档案重拉不串值；失败经 notice 提示）。
  const { favoriteIds, toggleFavorite } = useCardFavorites(activeLearnerId, setNotice);
  const [automaticAudio, setAutomaticAudio] = useState(false);
  const [mp3Enabled, setMP3Enabled] = useState(false);
  const [syncFailures, setSyncFailures] = useState<SyncFailure[]>([]);
  const [manualSync, setManualSync] = useState<"idle" | "syncing" | "done">("idle");
  // R02 遗留空归属 pending：家长确认弹窗状态、会话内已提示签名（节流：自动同步不反复弹窗，
  // 手动点「同步记录」可再次打开）与学生端「待家长确认」提示计数（仅提示、不处理）。
  const [legacyPending, setLegacyPending] = useState<{ ids: string[] }>();
  const [legacyTargetLearnerId, setLegacyTargetLearnerId] = useState("");
  const [legacyBusy, setLegacyBusy] = useState(false);
  const [legacyError, setLegacyError] = useState("");
  const [studentLegacyPendingCount, setStudentLegacyPendingCount] = useState(0);
  const legacyPromptedSignatureRef = useRef("");
  // 其他标签页作用域变化后本页已排定重载时置位，防连发广播重复排程。
  const scopeReloadPendingRef = useRef(false);
  const refresh = async (scope: DataScope = captureScope()) => {
    const learnerId = scope.learner;
    try {
      const [c, records, groups] = await Promise.all([
        all<Card>("cards", scope),
        listAttemptsForLearner(learnerId, scope),
        all<Collection>("collections", scope),
      ]);
      if (!isCurrentScope(scope)) return;
      setCollections(groups);
      setAllCards(c);
      setLocalDataReady(true);
      if (learnerId === learnerID()) setAttemptSnapshot({ learnerId, records });
    } catch (error) {
      if (error instanceof StaleScopeError || !isCurrentScope(scope)) return;
      if (learnerId === learnerID()) {
        setAttemptSnapshot(previous => previous?.learnerId === learnerId ? previous : { learnerId, records: null });
      }
      throw error;
    }
  };
  const loadLearners = async () => {
    const requestScope = captureScope();
    const data = await api<{ learners: Learner[]; activeLearnerId: string; sessionMode: SessionMode }>("/learners", {}, requestScope);
    if (!isCurrentScope(requestScope)) throw new StaleScopeError();
    setLearners(data.learners ?? []);
    const nextLearnerId = data.activeLearnerId || data.learners?.find(item => !item.archived)?.id || "";
    const nextMode: SessionMode = data.sessionMode === "student" ? "student" : "parent";
    configureSession(nextLearnerId, nextMode);
    setActiveLearnerId(nextLearnerId);
    setSessionMode(nextMode);
    legalizePageForMode(nextMode);
    // 并行加载当前档案的每日新词个数；失败时保持默认 5，不打扰主流程。
    if (nextLearnerId) {
      void api<Pick<DailyPlanSettingsValue, "newWordCount">>(`/learners/${nextLearnerId}/daily-settings`, {}, requestScope)
        .then((settings) => {
          if (isCurrentScope(requestScope) && settings.newWordCount > 0) setDailyNewWordCount(settings.newWordCount);
        })
        .catch(() => {});
    }
    return nextLearnerId;
  };
  const switchLearner = async (targetLearnerId: string, mode?: SessionMode) => {
    if (switchingLearner) return;
    setSwitchingLearner(true);
    player.stop();
    invalidateScope();
    const requestScope = captureScope();
    try {
      const res = await post<{ sessionMode: SessionMode; activeLearnerId: string }>("/session/learner", {
        learnerId: targetLearnerId,
        mode,
      }, undefined, requestScope);
      if (!isCurrentScope(requestScope)) return;
      const nextMode: SessionMode = res.sessionMode === "student" ? "student" : "parent";
      configureSession(res.activeLearnerId, nextMode);
      setActiveLearnerId(res.activeLearnerId);
      setSessionMode(nextMode);
      setExamLocked(false);
      setRecordPractice(undefined);
      setAttemptSnapshot(undefined);
      setIndex(0);
      legalizePageForMode(nextMode);
      await refresh();
      await synchronize(true);
    } catch (e) {
      if (!(e instanceof StaleScopeError)) {
        await loadLearners().catch(() => {});
        setNotice(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setSwitchingLearner(false);
    }
  };
  const unlockParentMode = async (password: string) => {
    setUnlockBusy(true);
    setUnlockError("");
    player.stop();
    invalidateScope();
    const requestScope = captureScope();
    try {
      const res = await post<{ sessionMode: SessionMode; activeLearnerId: string }>("/session/unlock", { password }, undefined, requestScope);
      if (!isCurrentScope(requestScope)) return;
      configureSession(res.activeLearnerId || activeLearnerId, "parent");
      if (res.activeLearnerId) setActiveLearnerId(res.activeLearnerId);
      setSessionMode("parent");
      setUnlockOpen(false);
      setRecordPractice(undefined);
      setAttemptSnapshot(undefined);
      setIndex(0);
      legalizePageForMode("parent");
      await synchronize(true);
    } catch (e) {
      if (!(e instanceof StaleScopeError)) {
        setUnlockError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setUnlockBusy(false);
    }
  };
  const synchronize = async (fresh = false, forceLegacyPrompt = false) => {
    const scope = captureScope();
    // 学生模式只更新「待家长确认」提示计数（repository 负责维持其排除行为，App 不回填不丢弃）
    if (scope.mode === "student") {
      try {
        const empty = await listEmptyLearnerPendingAttempts(scope);
        if (!isCurrentScope(scope)) return false;
        setStudentLegacyPendingCount(empty.length);
      } catch { /* 提示计数失败不阻断同步 */ }
      if (!isCurrentScope(scope)) return false;
    }
    try {
      const result = await sync(fresh);
      if (!isCurrentScope(scope)) return false;
      setSyncFailures(result.failures);
      if (result.changed) {
        await refresh(scope);
        if (!isCurrentScope(scope)) return false;
      }
      const pending = await pendingCount(scope);
      if (!isCurrentScope(scope)) return false;
      setConnection(pending > result.failures.length ? `${pending - result.failures.length} 条新记录等待同步` : "");
      return pending === 0;
    } catch (error) {
      if (error instanceof StaleScopeError || !isCurrentScope(scope)) return false;
      // R02 遗留拦截：同一会话同一批条目只弹一次（签名按账号+代际+id 集合）；
      // 关闭/取消后签名保留，自动同步不再反复弹窗，手动同步可强制重开。条目始终留队。
      if (error instanceof LegacyPendingConfirmationRequired && scope.mode === "parent") {
        const signature = legacyPendingSignature(scope.account, scope.epoch, error.ids);
        if (forceLegacyPrompt || legacyPromptedSignatureRef.current !== signature) {
          legacyPromptedSignatureRef.current = signature;
          setLegacyError("");
          setLegacyTargetLearnerId(scope.learner || activeLearnerId || learners.find(item => !item.archived)?.id || "");
          setLegacyPending({ ids: error.ids });
        }
        setConnection(`有 ${error.ids.length} 条历史答题记录待确认归属后同步`);
        return false;
      }
      await refresh(scope);
      if (!isCurrentScope(scope)) return false;
      const pending = await pendingCount(scope);
      if (!isCurrentScope(scope)) return false;
      setConnection(
        error instanceof APIError
          ? `同步失败：${error.message}`
          : pending
          ? `离线 · ${pending} 条记录等待同步`
          : "暂未连接服务器 · 使用当前账号的本地副本",
      );
      return false;
    }
  };
  const synchronizeManually = async () => {
    const scope = captureScope();
    setManualSync("syncing");
    try {
      const done = await synchronize(true, true);
      if (isCurrentScope(scope)) setManualSync(done ? "done" : "idle");
    } catch (e) {
      setManualSync("idle");
      if (isCurrentScope(scope)) setNotice("同步失败：" + String(e));
    }
  };
  // 取消/关闭确认框：条目保留在 pending，下次同步仍可处理；不主动触发同步，
  // 已提示签名保留使自动同步不反复弹窗（手动「同步记录」强制重开）。
  const closeLegacyPending = () => {
    if (legacyBusy) return;
    setLegacyPending(undefined);
    setLegacyError("");
  };
  const confirmLegacyPending = async (action: "assign" | "discard") => {
    if (legacyBusy) return;
    if (action === "discard" && !window.confirm("丢弃这批历史记录的同步？它们将不再上传到服务器，本机副本会保留。")) return;
    const scope = captureScope();
    setLegacyBusy(true);
    setLegacyError("");
    try {
      if (action === "assign") await resolveLegacyPendingAttempts(legacyTargetLearnerId, scope);
      else await discardLegacyPendingAttempts(scope);
      if (!isCurrentScope(scope)) return;
      legacyPromptedSignatureRef.current = "";
      setLegacyPending(undefined);
      await refresh(scope);
      if (!isCurrentScope(scope)) return;
      await synchronize(true, true);
    } catch (e) {
      if (isCurrentScope(scope)) setLegacyError(e instanceof Error ? e.message : String(e));
    } finally {
      if (isCurrentScope(scope)) setLegacyBusy(false);
    }
  };
  useEffect(() => {
    if (manualSync !== "done") return;
    const timer = window.setTimeout(() => setManualSync("idle"), 3000);
    return () => clearTimeout(timer);
  }, [manualSync]);
  useEffect(() => {
    void (async () => {
      try {
        configureSession(user.activeLearnerId || "", user.sessionMode === "student" ? "student" : "parent");
        await loadLearners().catch(() => {});
        await refresh();
        await synchronize();
        await refreshMedia().catch(() => {});
      } catch (e) {
        setNotice(String(e));
      }
    })();
    const retry = () => { void synchronize(); };
    window.addEventListener("online", retry);
    const timer = window.setInterval(retry, 30000);
    return () => {
      invalidateScope();
      clearInterval(timer);
      window.removeEventListener("online", retry);
    };
  }, []);
  // 多标签通知接收：另一页真实切换档案/模式（db 层 configureSession/configureAccount
  // 广播，冷启动确立不发）后，本页三元组不一致则提示并整页重载到当前 URL（URL 路由
  // 落回同页）。不用软刷新：选中卡片库/练习会话等页面级状态散布多组件，软切换易漏，
  // 且重载后以服务端会话重新确立身份、与广播一致不再触发，无循环；自身广播由
  // BroadcastChannel 不回声、再以三元组比对兜底。epoch 各页不同步、不参与比对。
  // 同步完成（changed）不在此广播：每页 30 秒自动同步已最终一致，高频提示反打扰
  // 进行中的练习/编辑，且无统一脏状态可判断，留置不做（见 tabSync.ts）。
  useEffect(() => {
    let reloadTimer: number | undefined;
    const unsubscribe = defaultTabSync.subscribeScope((remoteIdentity) => {
      if (scopeReloadPendingRef.current) return;
      if (sameScopeIdentity(captureScope(), remoteIdentity)) return;
      scopeReloadPendingRef.current = true;
      setNotice("其他标签页已切换学习档案或模式，本页将刷新到最新作用域。");
      // 短延迟让可见提示可读再重载（重载后 URL 路由落回同页并以服务端会话确立新身份）。
      reloadTimer = window.setTimeout(() => window.location.reload(), 1500);
    });
    return () => {
      unsubscribe();
      if (reloadTimer !== undefined) window.clearTimeout(reloadTimer);
    };
  }, []);
  useEffect(() => {
    if (page !== "语音库" && page !== "设置") return;
    let active = true;
    const checkEngine = () =>
      void api<{ ready: boolean; message: string; provider: string; automaticPreparation: boolean; mp3Enabled: boolean }>("/engine")
        .then((e) => {
          if (!active) return;
          setEngine(
            e.ready
              ? `Heart · 美式女声 · ${e.provider === "go" ? "Go" : "Python"} 本地引擎`
              : e.message,
          );
          setAutomaticAudio(e.automaticPreparation === true);
          setMP3Enabled(e.mp3Enabled === true);
        })
        .catch(() => active && setEngine("语音服务未连接，已下载录音仍可播放"));
    checkEngine();
    const engineTimer = window.setInterval(checkEngine, 5000);
    return () => {
      active = false;
      clearInterval(engineTimer);
    };
  }, [page]);
  useEffect(() => {
    player.stop();
    return () => player.stop();
  }, [page, index, speed, selected]);
  const cards = useMemo(() => allCards.filter(card => !card.deleted), [allCards]);
  const scopedCards = useMemo(() => cardsInCollection(cards, collections, selected), [cards, collections, selected]);
  // 「只看收藏」只作用于家长学习页闪卡 deck 数据（学生专注学习不走此开关，口径不变）。
  const learningCards = useMemo(() => {
    const sorted = sortCardsByEnglish(scopedCards);
    return onlyFavorites && sessionMode === "parent" ? filterFavoritedCards(sorted, favoriteIds) : sorted;
  }, [scopedCards, onlyFavorites, favoriteIds, sessionMode]);
  const currentAttempts = attemptSnapshot?.learnerId === activeLearnerId ? attemptSnapshot.records : undefined;
  const attempts = currentAttempts ?? emptyAttempts;
  const scopedAttempts = useMemo(() => {
    const ids = new Set(scopedCards.map(card => card.id));
    return attempts.filter(attempt => ids.has(attempt.cardId));
  }, [scopedCards, attempts]);
  const card = learningCards[index % Math.max(1, learningCards.length)];
  // 今日完成按服务端家庭时区日期计数（reviewTimezone 未知时回退浏览器本地日期，与旧口径一致）。
  const todayCount = countAttemptsToday(attempts, Date.now(), reviewTimezone);
  const activeLearner = useMemo(
    () => learners.find(item => item.id === activeLearnerId),
    [learners, activeLearnerId],
  );
  const workspaceKey = `${user.id}:${activeLearnerId}:${sessionMode}`;
  const practiceFromRecord = recordPractice?.learnerId === activeLearnerId ? recordPractice : undefined;
  const practiceCard = practiceFromRecord && cards.find(card => card.id === practiceFromRecord.cardId);
  const showLearningRecords = page === "学习记录" || page === "进度";
  useEffect(() => {
    if (sessionMode !== "student") {
      setExamLocked(false);
      setExamLockKnown(true);
      setExamLockFailed(false);
      return;
    }
    // 程序纠正走 replace：已确认锁定时当前非今日页一律回 /today（未知窗口不纠正
    // URL 以免销毁深链，按钮导航仍由 effectiveExamLocked 从严拦截）。
    if (routeExamLocked && page !== "任务") {
      navigate("任务", { replace: true });
    }
  }, [sessionMode, routeExamLocked, page, navigate]);

  // URL 路由挂载同步 + popstate：初始解析已在 page 初值完成，此处仅在当前地址
  // 非 canonical（根别名/尾斜杠）时 replaceState 纠正；后退/前进时按地址栏路径
  // 恢复页面且只 replace 纠正不 push。模式与锁经 ref 读最新值（handler 只注册一次）。
  useEffect(() => {
    const parsed = parseAppPath(window.location.pathname, sessionModeRef.current, routeExamLockedRef.current);
    if (parsed.corrected) {
      navigate(parsed.page, { replace: true });
    }
    const onPopState = () => {
      const next = parseAppPath(window.location.pathname, sessionModeRef.current, routeExamLockedRef.current);
      navigate(next.page, { replace: next.corrected });
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, [navigate]);

  // 切换档案或模式时旧确认状态作废，待新请求确认后才恢复导航判断。
  useEffect(() => {
    examLockSeqRef.current++;
    setExamLocked(false);
    setExamLockKnown(false);
    setExamLockFailed(false);
    setPendingAssignments(undefined);
    setDueReviewCount(undefined);
    setDueReviewFailed(false);
    setLocalDataReady(false);
    setResumableSession(undefined);
    setSessionView(undefined);
    setSessionPractice(undefined);
    setPracticeSessionActive(false);
    setReviewTimezone(undefined);
    setOnlyFavorites(false);
  }, [sessionMode, activeLearnerId]);

  // 初始加载即刷新锁状态（不跳过任务页首次加载）；离开任务页时再次刷新。
  // 加载失败保留最后确认状态并提示重试，不把错误当作未考试。
  useEffect(() => {
    if (sessionMode !== "student") return;
    if (!activeLearnerId) {
      setExamLocked(false);
      setExamLockKnown(false);
      return;
    }
    let active = true;
    const seq = ++examLockSeqRef.current;
    const learnerAtRequest = activeLearnerId;
    const scope = captureScope();
    void api<{ items: LockAssignment[] }>("/assignments", {}, scope)
      .then((res) => {
        if (!active || seq !== examLockSeqRef.current || !isCurrentScope(scope) || learnerID() !== learnerAtRequest) return;
        setExamLocked(isExamLocked(res.items ?? [], learnerAtRequest));
        setExamLockKnown(true);
        setExamLockFailed(false);
        setPendingAssignments(pendingAssignmentCount(res.items ?? [], learnerAtRequest));
      })
      .catch(() => {
        if (!active || seq !== examLockSeqRef.current || !isCurrentScope(scope) || learnerID() !== learnerAtRequest) return;
        setExamLockFailed(true);
        setPendingAssignments(undefined);
        setNotice("任务状态暂未更新，请重试");
      });
    return () => { active = false; };
  }, [sessionMode, activeLearnerId, page, examLockRetry]);

  // 今日到期复习计数：失败保留未知状态（dueReviewFailed），不显示为零。
  useEffect(() => {
    if (sessionMode !== "student" || !activeLearnerId) return;
    let active = true;
    const scope = captureScope();
    const learnerAtRequest = activeLearnerId;
    setDueReviewFailed(false);
    void fetchDailyReviewToday(learnerAtRequest)
      .then((res) => {
        if (!active || !isCurrentScope(scope) || learnerID() !== learnerAtRequest) return;
        // 服务端家庭时区（ReviewTodayResponse.timezone，与进度响应同源）供今日完成计数使用。
        if (res.timezone) setReviewTimezone(res.timezone);
        setDueReviewCount(
          res.items.filter((item) => !item.completed && !item.unavailable && item.card).length,
        );
      })
      .catch(() => {
        if (!active || !isCurrentScope(scope) || learnerID() !== learnerAtRequest) return;
        setDueReviewCount(undefined);
        setDueReviewFailed(true);
      });
    return () => { active = false; };
  }, [sessionMode, activeLearnerId, page, todayRetryTick]);

  // 按当前可用卡片协调会话并在变化时原子持久化（会话 + 事件），返回协调后会话。
  const reconcileAndPersist = async (session: StudySession, scope: DataScope): Promise<StudySession> => {
    if (session.status !== "active") return session;
    const available = new Set(cards.map((item) => item.id));
    const next = reconcileStudy(session, available);
    const changed =
      JSON.stringify([next.cardIds, next.index, next.status, next.droppedIds]) !==
      JSON.stringify([session.cardIds, session.index, session.status, session.droppedIds]);
    if (!changed) return session;
    const action = next.status === "completed" ? "completed" : next.status === "abandoned" ? "abandoned" : "reconciled";
    await saveStudySession(next, createStudySessionEvent(next, action), scope);
    return next;
  };

  // 本地数据就绪后恢复当前档案未完成会话（切档案由 scope 校验隔离，旧响应不串）。
  useEffect(() => {
    if (!localDataReady || !activeLearnerId) return;
    let active = true;
    const scope = captureScope();
    void (async () => {
      try {
        const found = await findActiveStudySession(scope);
        if (!active || !isCurrentScope(scope)) return;
        if (!found) {
          setResumableSession(undefined);
          return;
        }
        const next = await reconcileAndPersist(found, scope);
        if (!active || !isCurrentScope(scope)) return;
        setResumableSession(next.status === "active" ? next : undefined);
        setSessionView((current) =>
          current?.id === next.id ? next : current,
        );
      } catch {
        if (active && isCurrentScope(scope)) setResumableSession(undefined);
      }
    })();
    return () => { active = false; };
    // cards 仅经 localDataReady 门控读取最新协调基线
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [localDataReady, activeLearnerId, todayRetryTick]);

  // 学习页打开的会话在教材变化（删卡等）后自动协调跳过失效卡。
  useEffect(() => {
    if (!localDataReady || !sessionView || sessionView.status !== "active" || sessionBusyRef.current) return;
    let cancelled = false;
    const scope = captureScope();
    const current = sessionView;
    void (async () => {
      sessionBusyRef.current = true;
      try {
        const next = await reconcileAndPersist(current, scope);
        if (cancelled || !isCurrentScope(scope) || next === current) return;
        setSessionView(next);
        setResumableSession(next.status === "active" ? next : undefined);
      } catch {
        // 协调保存失败保留旧会话，头部重试入口（保存并退出/步进）会再次尝试
      } finally {
        sessionBusyRef.current = false;
      }
    })();
    return () => { cancelled = true; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cards, localDataReady, sessionView?.id, sessionView?.status]);

  const attemptedCardIds = useMemo(
    () => new Set(attempts.map((attempt) => attempt.cardId)),
    [attempts],
  );
  const newWordCount = useMemo(
    () => pickNewWordIds(learningCards, attemptedCardIds, Number.MAX_SAFE_INTEGER).length,
    [learningCards, attemptedCardIds],
  );
  const todayLoading =
    sessionMode === "student" &&
    !!activeLearnerId &&
    (!localDataReady ||
      currentAttempts === undefined ||
      pendingAssignments === undefined ||
      dueReviewCount === undefined);
  const todayFailed = sessionMode === "student" && (examLockFailed || dueReviewFailed);
  const todayAction =
    sessionMode === "student" && activeLearnerId && !todayLoading && !todayFailed
      ? todayPrimary({
          examRun: examLockKnown && examLocked,
          resumeStudy: !!resumableSession,
          pendingAssignments: pendingAssignments ?? 0,
          dueReview: dueReviewCount ?? 0,
          newWords: newWordCount,
          hasContent: cards.length > 0,
        })
      : undefined;
  const resumeStudyLabel = resumableSession
    ? `${resumableSession.collectionId === "all" ? "全部卡片库" : collections.find((item) => item.id === resumableSession.collectionId)?.name || "当前教材"} · 还剩 ${Math.max(0, resumableSession.cardIds.length - resumableSession.index)} 个单词`
    : undefined;

  const retryToday = () => {
    setExamLockFailed(false);
    setDueReviewFailed(false);
    setExamLockRetry((n) => n + 1);
    setTodayRetryTick((n) => n + 1);
  };
  const scrollToTodayAnchor = (id: string) => {
    document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  const stepSession = async (session: StudySession, action: "next" | "prev" | "abandon") => {
    if (sessionBusyRef.current) return;
    sessionBusyRef.current = true;
    setSessionSaving(true);
    const scope = captureScope();
    try {
      const next = stepStudy(session, action);
      const eventAction = action === "abandon" ? "abandoned" : next.status === "completed" ? "completed" : action;
      await saveStudySession(next, createStudySessionEvent(next, eventAction), scope);
      if (!isCurrentScope(scope)) return;
      // 保存成功后才更新界面；失败保留旧 index（catch 分支）
      if (action === "abandon") {
        setSessionView(undefined);
        setResumableSession(undefined);
      } else {
        setSessionView(next);
        setResumableSession(next.status === "active" ? next : undefined);
      }
    } catch (error) {
      if (isCurrentScope(scope)) setNotice("学习进度保存失败，请重试：" + String(error));
    } finally {
      sessionBusyRef.current = false;
      setSessionSaving(false);
    }
  };

  const startNewWordsSession = async () => {
    if (sessionBusyRef.current || !activeLearnerId) return;
    if (currentAttempts === undefined) {
      setNotice("学习记录还在加载，请稍后再试，以免选错新词。");
      return;
    }
    const exclude = new Set(resumableSession?.cardIds ?? []);
    const freshIds = pickNewWordIds(learningCards, attemptedCardIds, dailyNewWordCount, exclude);
    if (freshIds.length === 0) {
      setNotice("当前卡片库没有可学的新词了，可以切换卡片库或让家长添加教材。");
      return;
    }
    sessionBusyRef.current = true;
    setSessionSaving(true);
    const scope = captureScope();
    try {
      const session = createStudySession(activeLearnerId, selected, freshIds);
      await saveStudySession(session, createStudySessionEvent(session, "created"), scope);
      if (!isCurrentScope(scope)) return;
      setResumableSession(session);
      setSessionView(session);
      setSessionPractice(undefined);
      navigate("学习");
    } catch (error) {
      if (isCurrentScope(scope)) setNotice("学习会话保存失败，请重试：" + String(error));
    } finally {
      sessionBusyRef.current = false;
      setSessionSaving(false);
    }
  };

  const resumeStudySession = () => {
    if (!resumableSession) return;
    setSessionView(resumableSession);
    navigate("学习");
  };

  // 会话列表只冻结 ID，渲染时以现行卡片为准（教材编辑后内容更新，删除由协调跳过）。
  const sessionViewCards = useMemo(
    () =>
      sessionView
        ? sessionView.cardIds
            .map((id) => cards.find((item) => item.id === id))
            .filter((item): item is Card => !!item && !item.deleted)
        : [],
    [sessionView, cards],
  );
  const sessionCurrentCard =
    sessionView?.status === "active" ? sessionViewCards[sessionView.index] : undefined;
  const sessionNextCard =
    sessionView?.status === "active" ? sessionViewCards[sessionView.index + 1] : undefined;
  const completedPracticeIds = useMemo(
    () =>
      sessionView?.status === "completed"
        ? practiceCardIdsForSession(sessionView, new Set(cards.map((item) => item.id)))
        : [],
    [sessionView, cards],
  );
  const sessionPracticeCards = useMemo(
    () =>
      sessionPractice
        ? sessionPractice.cardIds
            .map((id) => cards.find((item) => item.id === id))
            .filter((item): item is Card => !!item && !item.deleted)
        : [],
    [sessionPractice, cards],
  );

  // R09 学生外壳接线：家长入口走既有密码解锁弹窗；学生导航经编程守卫
  // （考试锁定时仅今日，effectiveExamLocked 已并入「状态未知」，守卫优先级高于专注隐藏）；
  // 专注模式在学生学习会话或练习会话（子组件回调提升）进行中隐藏导航，不卸载业务组件。
  const openParentUnlock = () => {
    setUnlockError("");
    setUnlockOpen(true);
  };
  const navigateStudent = (target: StudentPage) => {
    if (resolveStudentNavigation(target, effectiveExamLocked) === null) {
      navigate("任务", { replace: true });
      return;
    }
    navigate(studentInternalPage(target));
  };
  const studentFocusMode = isStudentFocusSession({
    sessionMode,
    internalPage: page,
    sessionStatus: sessionView?.status,
    hasCurrentCard: !!sessionCurrentCard,
    practiceSessionActive,
  });
  // 学生教材的学习/练习入口同样受考试锁守卫（目录页在锁定时本就不可达，这里再兜一层）。
  const openStudentUnit = (collectionId: string, destination: "学习" | "练习") => {
    if (effectiveExamLocked) {
      navigate("任务", { replace: true });
      return;
    }
    selectCollection(collectionId);
    navigate(destination);
  };
  const logoutFamilyAccount = async () => {
    try {
      await post("/auth/logout", {});
      player.stop();
      window.location.reload();
    } catch (e) {
      setNotice(String(e));
    }
  };

  const navigation = sessionMode === "student"
    ? effectiveExamLocked
      ? ([["任务", ClipboardList]] as const)
      : ([
          ["任务", ClipboardList],
          ["学习", Home],
          ["练习", Pencil],
          ["进度", BarChart3],
        ] as const)
    : ([
        ["任务", ClipboardList],
        ["学习", Home],
        ["练习", Pencil],
        // 菜单显示名「教材」、位置在卡片库上方；页面键仍为「教材目录」（路由/守卫口径不变）。
        ["教材目录", BookMarked, "教材"],
        ["卡片库", BookOpen],
        ["公共资料库", BookOpen],
        ["语音库", Headphones],
        ["学习记录", BarChart3],
        ["设置", Settings],
      ] as const);
  const contentClassName = `content${page === "学习" ? " study-content" : page === "练习" ? " practice-content" : page === "卡片库" ? " library-content" : ""}`;
  const contentNode = (
    <>
          {/* 学生端不展示工程化同步状态文案（自动同步照常进行）；家长顶栏保留原状态行 */}
          {sessionMode === "parent" && connection && <p className="connection-status" role="status">{connection}</p>}
          {/* 卡片学习/按教材目录选单元的视图切换已移除：选单元统一走共用 UnitScopePicker，
              教材本身在侧栏「教材」页维护（compact 嵌入视图随之退役）。 */}
          {/* 选单元入口收口：练习页由页内范围条承担，家长自由闪卡由 StudyDeck 顶栏承担；
              学生学习会话启动面保留 App 层紧凑选择条（专注会话进行中不显示）。 */}
          {page === "学习" && sessionMode === "student" && !sessionCurrentCard && (
            <div className="study-scope-bar">
              <UnitScopePicker collections={collections} cards={cards} selected={selected} onSelect={selectCollection} title="选择学习范围" />
            </div>
          )}
          {notice && (
            <div role="alert" className="notice">
              {notice}
              <button onClick={() => setNotice("")}>关闭</button>
            </div>
          )}
          {syncFailures.length > 0 && sessionMode === "student" && (
            <p className="connection-status" role="status">
              有记录已保存到本机、还没有上传成功，请家长处理一下。
            </p>
          )}
          {sessionMode === "student" && studentLegacyPendingCount > 0 && (
            <p className="connection-status" role="status">
              有 {studentLegacyPendingCount} 条历史记录待家长确认后同步。
            </p>
          )}
          {syncFailures.length > 0 && sessionMode === "parent" && (
            <details className="connection-status">
              <summary>{syncFailures.length} 条记录无法上传，其他记录可继续同步</summary>
              <p>冲突记录可选择用我的版本覆盖或恢复服务器版本；其他失败可在卡片库更正后重试，或丢弃被拒绝的本地修改。</p>
              <ul>
                {syncFailures.map(failure => (
                  <li key={failure.queue[0] + failure.item.id}>
                    {syncItemLabel(failure.item)}：{failure.message}{" "}
                    {failure.conflict ? (
                      <>
                        <button type="button" onClick={async () => {
                          if (!window.confirm("用我的版本覆盖服务端版本？本地修改将以服务端最新版本为基础重新推送。")) return;
                          const scope = captureScope();
                          try {
                            await rebaseToServerVersion(failure, scope);
                            if (!isCurrentScope(scope)) return;
                            await refresh(scope);
                            await synchronize(true);
                          } catch (error) {
                            if (isCurrentScope(scope)) setNotice(String(error));
                          }
                        }}>用我的版本覆盖</button>{" "}
                        <button type="button" onClick={async () => {
                          if (!window.confirm("恢复服务器版本？本地未同步的修改将被丢弃，改为服务端版本。")) return;
                          const scope = captureScope();
                          try {
                            await takeServerVersion(failure, scope);
                            if (!isCurrentScope(scope)) return;
                            await refresh(scope);
                            await synchronize(true);
                          } catch (error) {
                            if (isCurrentScope(scope)) setNotice(String(error));
                          }
                        }}>恢复服务器版本</button>
                      </>
                    ) : (
                      <button type="button" onClick={async () => {
                        if (!window.confirm("丢弃这条未同步的修改？有服务端版本时会恢复该版本。")) return;
                        const scope = captureScope();
                        try {
                          await discardSyncFailure(failure, scope);
                          if (!isCurrentScope(scope)) return;
                          await refresh(scope);
                          await synchronize(true);
                        } catch (error) {
                          if (isCurrentScope(scope)) setNotice(String(error));
                        }
                      }}>丢弃本地修改</button>
                    )}
                  </li>
                ))}
              </ul>
            </details>
          )}
          {page === "任务" && sessionMode === "student" && (
            <StudentToday
              learnerName={activeLearner?.name}
              loading={todayLoading}
              loadFailed={todayFailed}
              primary={todayAction ?? (activeLearnerId ? undefined : "no-content")}
              pendingAssignments={pendingAssignments ?? 0}
              dueReview={dueReviewCount ?? 0}
              newWords={newWordCount}
              newWordLimit={dailyNewWordCount}
              resumeStudyLabel={resumeStudyLabel}
              todayDoneCount={todayCount}
              onRetry={retryToday}
              onResumeExam={() => scrollToTodayAnchor("assignments-panel")}
              onResumeStudy={resumeStudySession}
              onAssignment={() => scrollToTodayAnchor("assignments-panel")}
              onReview={() => scrollToTodayAnchor("daily-review-card")}
              onNewWords={() => void startNewWordsSession()}
            />
          )}
          {page === "任务" && (
            <AssignmentsPage
              key={workspaceKey}
              sessionMode={sessionMode}
              learners={learners}
              activeLearnerId={activeLearnerId}
              activeLearnerName={activeLearner?.name}
              collections={collections}
              speed={speed}
              onLearnNew={sessionMode === "student" ? () => void startNewWordsSession() : undefined}
              onSaved={async () => {
                await refresh();
                void synchronize();
              }}
              onError={setNotice}
              onExamLockChange={handleExamLockChange}
              onPracticeSessionChange={setPracticeSessionActive}
              favoriteIds={favoriteIds}
              onToggleFavorite={toggleFavorite}
              initialCreateCollectionId={assignPrefill?.collectionId}
              initialCreateNonce={assignPrefill?.nonce}
            />
          )}
          {page === "教材目录" && sessionMode === "parent" && (
            <CourseCatalogPage
              learnerId={activeLearnerId}
              learnerName={activeLearner?.name || user.displayName}
              sessionMode={sessionMode}
              allCollections={collections}
              onOpenUnit={(collectionId) => {
                selectCollection(collectionId);
                navigate("学习");
              }}
              onOpenCards={(collectionId) => {
                selectCollection(collectionId);
                navigate("卡片库");
              }}
              onAssignUnit={(collectionId) => {
                setAssignPrefill({ collectionId, nonce: Date.now() });
                navigate("任务");
              }}
              onCatalogChanged={async () => {
                await synchronize(true);
              }}
              onError={setNotice}
            />
          )}
          {page === "学生教材" && sessionMode === "student" && (
            <StudentCatalog
              key={workspaceKey}
              learnerId={activeLearnerId}
              onOpenUnit={(collectionId) => openStudentUnit(collectionId, "学习")}
              onOpenPracticeUnit={(collectionId) => openStudentUnit(collectionId, "练习")}
              onError={setNotice}
            />
          )}
          {page === "学习" && (
            <>
              {sessionMode === "student" ? (
                sessionView?.status === "completed" ? (
                  <div className="panel study-session-complete">
                    <div className="big-emoji">🌟</div>
                    <h2>学完啦</h2>
                    <p>
                      浏览了 {completedPracticeIds.length} 个单词
                      {sessionView.droppedIds.length > 0
                        ? `，${sessionView.droppedIds.length} 个单词已从教材移除`
                        : ""}
                      。先练一练这 {completedPracticeIds.length} 个词，记得更牢。
                    </p>
                    <div className="actions">
                      <button
                        type="button"
                        className="primary"
                        disabled={completedPracticeIds.length === 0}
                        onClick={() => {
                          setSessionPractice({ cardIds: completedPracticeIds, learnerId: activeLearnerId });
                          setSessionView(undefined);
                          navigate("练习");
                        }}
                      >
                        练这 {completedPracticeIds.length} 个词 →
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setSessionView(undefined);
                          navigate("任务");
                        }}
                      >
                        返回今日
                      </button>
                    </div>
                  </div>
                ) : sessionView?.status === "abandoned" ? (
                  <div className="panel study-session-complete">
                    <h2>这次学习无法继续</h2>
                    <p className="muted">这次学习里的单词都已从教材移除，不能继续学习了。</p>
                    <button
                      type="button"
                      className="primary"
                      onClick={() => {
                        setSessionView(undefined);
                        navigate("任务");
                      }}
                    >
                      返回今日
                    </button>
                  </div>
                ) : sessionCurrentCard && sessionView ? (
                  <StudyFocusDeck
                    key={sessionView.id}
                    card={sessionCurrentCard}
                    cards={cards}
                    index={sessionView.index}
                    total={sessionViewCards.length}
                    speed={speed}
                    saving={sessionSaving}
                    nextCard={sessionNextCard}
                    onPrev={() => void stepSession(sessionView, "prev")}
                    onNext={() => void stepSession(sessionView, "next")}
                    onExit={() => {
                      player.stop();
                      setSessionView(undefined);
                      navigate("任务");
                    }}
                  />
                ) : sessionView ? (
                  <div className="panel" role="status">正在准备这次学习…</div>
                ) : (
                  <div className="panel student-session-launcher">
                    {resumableSession && (
                      <>
                        <h2>继续上次学习</h2>
                        <p className="muted">{resumeStudyLabel}</p>
                        <div className="actions">
                          <button type="button" className="primary" onClick={resumeStudySession}>继续学习 →</button>
                          <button
                            type="button"
                            disabled={sessionSaving}
                            onClick={() => void stepSession(resumableSession, "abandon")}
                          >
                            放弃这次学习
                          </button>
                        </div>
                      </>
                    )}
                    {newWordCount > 0 ? (
                      <>
                        <h2>学习新词</h2>
                        <p className="muted">先认一认 {Math.min(dailyNewWordCount, newWordCount)} 个还没有练过的新词，学完可以接着练一练。</p>
                        <button
                          type="button"
                          className="primary"
                          disabled={sessionSaving}
                          onClick={() => void startNewWordsSession()}
                        >
                          学习新词 →
                        </button>
                      </>
                    ) : !resumableSession ? (
                      <p>
                        {cards.length
                          ? "这个范围的新词都练过啦，可以切换卡片库，或到“练习”页复习旧词。"
                          : "还没有学习内容，请家长添加教材后再来学习。"}
                      </p>
                    ) : null}
                  </div>
                )
              ) : card ? (
                <div className="learning-layout study-layout">
                  <StudyDeck key={`${workspaceKey}:${selected}`} card={card} cards={cards} index={index} total={learningCards.length} speed={speed} root={studyRoot}
                    favorited={favoriteIds.has(card.id)} onToggleFavorite={toggleFavorite}
                    onlyFavorites={onlyFavorites}
                    onOnlyFavoritesChange={(next) => { setOnlyFavorites(next); setIndex(0); }}
                    scopePicker={<UnitScopePicker collections={collections} cards={cards} selected={selected} onSelect={selectCollection} title="选择学习范围" />}
                    onNext={() => { player.stop(); setIndex(value => value + 1); }}
                    onPrev={() => {
                      player.stop();
                      setIndex(value => {
                        const len = Math.max(1, learningCards.length);
                        const pos = ((value % len) + len) % len;
                        return pos === 0 ? value + len - 1 : value - 1;
                      });
                    }}
                    onPractice={() => navigate("练习")} />
                </div>
              ) : onlyFavorites && scopedCards.length ? (
                <div className="panel">
                  <p>还没有收藏的卡片。点击卡片右上角的星形即可收藏，收藏后会长期保留。</p>
                  <button type="button" onClick={() => { setOnlyFavorites(false); setIndex(0); }}>关闭「只看收藏」，查看全部卡片</button>
                </div>
              ) : (
                <div className="panel">
                  {cards.length ? "所选卡片库暂无卡片。可以切换卡片库，或到卡片库添加。" : "还没有卡片。可以到“公共资料库”添加教材或复制卡片库，或在卡片库中自行创建。"}
                </div>
              )}
            </>
          )}
          {page === "练习" && sessionPractice?.learnerId === activeLearnerId ? <>
            <button type="button" onClick={() => { setSessionPractice(undefined); navigate("任务"); }}>返回今日</button>
            <ReviewPractice key={`${workspaceKey}:session-practice:${sessionPractice.cardIds.join(",")}`}
              favoriteIds={favoriteIds} onToggleFavorite={toggleFavorite}
              cards={sessionPracticeCards} attempts={attempts} learnerId={activeLearnerId} mode="translate" initialMode="translate" initialCards={sessionPracticeCards} scope="all" speed={speed}
              sound={readKeySound()} onSaved={async () => { await refresh(); void synchronize(); }}
              onError={setNotice} onSessionActiveChange={setPracticeSessionActive} />
          </> : page === "练习" && (practiceCard && practiceFromRecord ? <>
            <button type="button" onClick={() => navigate(practiceFromRecord.returnPage)}>返回学习记录</button>
            <ReviewPractice key={`${workspaceKey}:${practiceCard.id}:${practiceFromRecord.mode}`}
              favoriteIds={favoriteIds} onToggleFavorite={toggleFavorite}
              cards={[practiceCard]} attempts={attempts} learnerId={activeLearnerId} mode={practiceFromRecord.mode} scope="all" speed={speed}
              sound={readKeySound()} onSaved={async () => { await refresh(); void synchronize(); }}
              onError={setNotice} onSessionActiveChange={setPracticeSessionActive} />
          </> : (
            <Practice
              key={`${workspaceKey}:${selected}`}
              cards={scopedCards}
              attempts={scopedAttempts}
              collections={collections}
              allCards={cards}
              onSelectCollection={selectCollection}
              learnerId={activeLearnerId}
              favoriteIds={favoriteIds}
              onToggleFavorite={toggleFavorite}
              collectionId={selected}
              collectionName={selected === "all" ? "全部卡片库" : selected === "unassigned" ? "未分组" : collections.find(group => group.id === selected)?.name || "卡片库"}
              speed={speed}
              onSaved={async () => {
                await refresh();
                void synchronize();
              }}
              onError={setNotice}
              onSessionActiveChange={setPracticeSessionActive}
            />
          ))}
          {page === "卡片库" && (
            <>
              <CollectionManager
                collections={collections}
                selected={selected}
                cards={cards}
                labelFilter={labelFilter}
                onLabelFilterChange={updateLabelFilter}
                onSelect={selectCollection}
                onError={setNotice}
                onSaved={async () => {
                  await refresh();
                  void synchronize();
                }}
              />
              <CardLibrary
                collections={collections}
                selected={selected}
                cards={scopedCards}
                favoriteIds={favoriteIds}
                onToggleFavorite={toggleFavorite}
                deletedCards={allCards.filter((c) => c.deleted)}
                speed={speed}
                onSaved={async () => {
                  await refresh();
                  void synchronize();
                }}
                onError={setNotice}
              />
            </>
          )}
          {page === "公共资料库" && (
            <PublicLibrary
              admin={false}
              speed={speed}
              onError={setNotice}
              onSectionAdded={async () => { await synchronize(true); }}
              onOpenFamilyCatalog={() => navigate("教材目录")}
              onCopied={async (id) => {
                await synchronize(true);
                selectCollection(id);
                navigate("卡片库");
              }}
            />
          )}
          {page === "语音库" && (
            <AudioLibraryPage
              cards={cards}
              collections={collections}
              scope={audioScope}
              onScopeChange={setAudioScope}
              speed={speed}
              engine={engine}
              automaticAudio={automaticAudio}
              mp3Enabled={mp3Enabled}
              onError={setNotice}
            />
          )}
          {showLearningRecords && page === "进度" && sessionMode === "student" && (
            <StudentProgressView
              key={workspaceKey}
              learnerName={activeLearner?.name}
              learnerId={activeLearnerId}
              attempts={currentAttempts}
              speed={speed}
              onSpeedChange={setSpeed}
              onParent={openParentUnlock}
              onLogout={() => void logoutFamilyAccount()}
              onGoPractice={() => navigateStudent("practice")}
              onRetry={() => {
                void refresh().catch((e) => setNotice(String(e)));
              }}
            />
          )}
          {showLearningRecords && sessionMode === "parent" && (
            <LearningRecords key={workspaceKey} title={page} learnerName={activeLearner?.name}
              selected={selected} collections={collections} onSelectCollection={selectCollection}
              cards={scopedCards} allCards={allCards} learnerId={activeLearnerId}
              profileAttempts={currentAttempts} onTasks={() => navigate("任务")}
              onPractice={(card, mode) => {
                setRecordPractice({ cardId: card.id, learnerId: activeLearnerId, mode, returnPage: page });
                navigate("练习");
              }}
              attempts={currentAttempts && selected !== "all" ? scopedAttempts : currentAttempts} />
          )}
          {page === "设置" && sessionMode === "parent" && (
            <div className="panel">
              <LearnerManager
                learners={learners}
                activeLearnerId={activeLearnerId}
                onChanged={async () => {
                  await loadLearners();
                  await refresh();
                }}
                onSwitch={switchLearner}
                onError={setNotice}
              />
              <DailyPlanSettings
                learnerId={activeLearnerId}
                onSaved={(settings) => setDailyNewWordCount(settings.newWordCount)}
                onError={setNotice}
              />
              <AccountSettings
                user={user}
                onUserUpdated={onUserUpdated}
                onUpdated={async () => {
                  await synchronize(true);
                }}
                onError={setNotice}
              />
              <h3>数据备份</h3>
              <p>
                卡片与答题记录保存在浏览器和服务器 SQLite 中，音频文件保存在服务器 data/audio 下。
              </p>
              <FamilyBackupPanel
                onUpdated={async () => {
                  await synchronize(true);
                }}
                onNotice={setNotice}
              />
            </div>
          )}
    </>
  );
  const legacyPendingModalNode = (
    <ModalDialog
      open={!!legacyPending && sessionMode === "parent"}
      title="历史答题记录待确认归属"
      busy={legacyBusy}
      onClose={closeLegacyPending}
    >
      <p>
        检测到 {legacyPending?.ids.length ?? 0} 条没有归属档案的历史答题记录，本次同步已暂停。
        请指定要归入的学习档案后继续上传，或丢弃这批记录的同步。
      </p>
      <label>
        归入档案{" "}
        <select
          value={legacyTargetLearnerId}
          disabled={legacyBusy || learners.filter((item) => !item.archived).length === 0}
          onChange={(event) => setLegacyTargetLearnerId(event.target.value)}
        >
          {learners.filter((item) => !item.archived).length === 0 && <option value="">暂无可选档案</option>}
          {learners.filter((item) => !item.archived).map((learner) => (
            <option key={learner.id} value={learner.id}>{learner.name}</option>
          ))}
        </select>
      </label>
      {learners.filter((item) => !item.archived).length === 0 && (
        <p className="muted">当前没有可选择的档案，只能丢弃这批记录的同步。</p>
      )}
      <p className="muted">丢弃仅停止上传：记录从待同步队列移除、不再推送，本机历史副本保留。</p>
      {legacyError && <p className="notice" role="alert">{legacyError}</p>}
      <div className="actions">
        <button type="button" className="primary" disabled={legacyBusy || !legacyTargetLearnerId} onClick={() => void confirmLegacyPending("assign")}>
          归入所选档案并同步
        </button>
        <button type="button" disabled={legacyBusy} onClick={() => void confirmLegacyPending("discard")}>
          丢弃这批记录
        </button>
        <button type="button" disabled={legacyBusy} onClick={closeLegacyPending}>
          稍后处理
        </button>
      </div>
    </ModalDialog>
  );
  const unlockModalNode = (
      <UnlockModal
        open={unlockOpen}
        busy={unlockBusy}
        error={unlockError}
        onClose={() => setUnlockOpen(false)}
        onSubmit={unlockParentMode}
      />
  );
  const studentLockNotice =
    sessionMode === "student" ? (
      examLockKnown && examLocked ? (
        <p className="student-lock-notice" role="status">
          测验进行中，已锁定其他页面，完成后会自动解锁。
        </p>
      ) : !examLockKnown && !examLockFailed ? (
        <p className="student-lock-notice" role="status">
          正在确认任务状态…
        </p>
      ) : examLockFailed ? (
        <p className="student-lock-notice" role="alert">
          任务状态暂未更新，请重试。{" "}
          <button
            type="button"
            onClick={() => {
              setExamLockFailed(false);
              setExamLockRetry((n) => n + 1);
            }}
          >
            重试获取任务状态
          </button>
        </p>
      ) : undefined
    ) : undefined;
  if (sessionMode === "student") {
    return (
      <>
        <StudentShell
          page={studentPageForInternalPage(page)}
          onNavigate={navigateStudent}
          learnerName={activeLearner?.name ?? ""}
          locked={effectiveExamLocked}
          focusMode={studentFocusMode}
          onParent={openParentUnlock}
          lockNotice={studentLockNotice}
        >
          <div className={contentClassName}>{contentNode}</div>
        </StudentShell>
        {unlockModalNode}
      </>
    );
  }
  return (
    <>
      <ParentShell
        pageLabel={page}
        navItems={navigation}
        navigationOpen={navigationOpen}
        navToggleRef={navigationToggle}
        onToggleNavigation={() => setNavigationOpen((open) => !open)}
        onNavigate={(name) => {
          navigate(name);
          if (navigationOpen) closeNavigation();
        }}
        onCloseNavigation={(focusToggle) => {
          setNavigationOpen(false);
          if (focusToggle) navigationToggle.current?.focus();
        }}
        sidebarFooter={(
          <>
            <div className="account-badge">
              <b>{user.displayName}</b>
              <small>学习账号</small>
              <button onClick={() => void logoutFamilyAccount()}>
                退出登录
              </button>
            </div>
          </>
        )}
        topActions={(
          <>
            <LearnerSwitcher
              learners={learners}
              activeLearnerId={activeLearnerId}
              sessionMode={sessionMode}
              busy={switchingLearner}
              onSwitch={switchLearner}
              onRequestUnlock={openParentUnlock}
            />
            <button className="sync-button" aria-label="同步记录" aria-busy={manualSync === "syncing"}
              disabled={manualSync === "syncing"}
              title={manualSync === "syncing" ? "正在同步卡片库、卡片和答题记录" : manualSync === "done" ? "卡片库、卡片和答题记录已同步" : "同步当前账号的全部卡片库、卡片和答题记录"}
              onClick={() => void synchronizeManually()}>
              {manualSync === "done" ? <Check size={16} aria-hidden="true" /> : <RotateCw size={16} aria-hidden="true" />}
              <span>{manualSync === "syncing" ? "同步中…" : manualSync === "done" ? "已同步" : "同步记录"}</span>
            </button>
            <span className="sync-announcement" role="status">{manualSync === "syncing" ? "正在同步卡片库、卡片和答题记录" : manualSync === "done" ? "卡片库、卡片和答题记录已同步" : ""}</span>
            <SpeedSwitch speed={speed} onChange={setSpeed} />
            <ThemeMenu />
          </>
        )}
        contentClassName={contentClassName}
      >
        {contentNode}
      </ParentShell>
      {unlockModalNode}
      {legacyPendingModalNode}
    </>
  );
}

async function pendingCount(scope: DataScope = captureScope()) {
  const counts = await Promise.all([
    count("pendingCollections", scope),
    count("pendingCards", scope),
    count("pendingAttempts", scope),
  ]);
  return counts.reduce((total, value) => total + value, 0);
}

function syncItemLabel(item: SyncFailure["item"]) {
  if ("name" in item) return item.name.trim() || "未命名卡片库";
  if ("word" in item) return item.word;
  return `答题记录（${item.answer || modeNames[item.mode]}）`;
}

type PracticeProps = {
  cards: Card[];
  attempts: Attempt[];
  speed: Speed;
  onSaved: () => Promise<void>;
  onError: (s: string) => void;
  // 当前档案收藏集合与切换回调（题卡星形用；未传时不渲染）。
  favoriteIds?: ReadonlySet<string>;
  onToggleFavorite?: (cardId: string) => void;
  // 练习会话进行中回调（提升到 App 供专注模式隐藏学生导航；小结后回调 false）。
  onSessionActiveChange?: (active: boolean) => void;
};

/** 快速练词落地页题型卡文案（图标随主题变量着色，仅布局参考图，配色沿用主题）。 */
const practiceModeCards: Record<Mode, { tagline: string; desc: string; Icon: typeof Languages }> = {
  translate: { tagline: "核心拼写", desc: "看中文意思拼写英文", Icon: Languages },
  "en-to-zh": { tagline: "快速认词", desc: "看英文回忆中文释义", Icon: BookOpen },
  dictation: { tagline: "听音辨形", desc: "听标准发音写出单词", Icon: Headphones },
  cloze: { tagline: "语境运用", desc: "在语境中补全目标词", Icon: PenLine },
  order: { tagline: "语感训练", desc: "把打乱词语排成句子", Icon: ListOrdered },
  "word-order": { tagline: "低龄友好", desc: "点击字母块拼出单词", Icon: Blocks },
};
const classicPracticeModes = practiceModes.filter((item): item is Mode => item !== "typing");
const practiceScopeOptions: { value: PracticeScope; label: string }[] = [
  { value: "due", label: "待复习与新卡" },
  { value: "mistakes", label: "需要再练" },
  { value: "all", label: "全部卡片" },
];

function Practice(props: PracticeProps & {
  collectionId: string; collectionName: string; learnerId: string;
  collections: Collection[]; allCards: Card[]; onSelectCollection: (id: string) => void;
}) {
  const [{ mode, round }, setPractice] = useState<{ mode: PracticeMode | "paper"; round: number }>({ mode: "translate", round: 0 });
  const [scope, setScope] = useState<PracticeScope>("due");
  const [sound, setSound] = useState(readKeySound);
  const [progress, setProgress] = useState<ReviewProgressResponse>();
  const [progressTick, setProgressTick] = useState(0);
  // 落地页（场景/范围/题型卡）与详情页（原有开始面板）两态；答题进行中隐藏落地页头。
  const [showLanding, setShowLanding] = useState(true);
  const [mixed, setMixed] = useState(false);
  const [sessionActive, setSessionActive] = useState(false);
  const scene: "quick" | "typing" | "paper" = mode === "typing" ? "typing" : mode === "paper" ? "paper" : "quick";

  useEffect(() => {
    let active = true;
    void fetchReviewProgress(props.learnerId, props.collectionId)
      .then((res) => {
        if (active) setProgress(res);
      })
      .catch(() => {
        // 离线或请求失败时平滑降级到本地队列
        if (active) setProgress(undefined);
      });
    return () => {
      active = false;
    };
  }, [props.learnerId, props.collectionId, progressTick]);

  // 落地页计数（只读复用既有队列口径，不改排序）：题型卡为该模式在当前范围的可练题数，
  // 范围胶囊为中译英在各范围的队列长度；智能混练为听写队列截至一轮 5 题的可用题数。
  const landingCounts = useMemo(() => {
    const perMode = {} as Record<Mode, number>;
    for (const item of classicPracticeModes) {
      perMode[item] = studyQueueWithProgress(props.cards, props.attempts, item, scope, progress).length;
    }
    const perScope = {} as Record<PracticeScope, number>;
    for (const option of practiceScopeOptions) {
      perScope[option.value] = studyQueueWithProgress(props.cards, props.attempts, "translate", option.value, progress).length;
    }
    return { perMode, perScope };
  }, [props.cards, props.attempts, scope, progress, progressTick]);

  const handleSessionActive = useCallback((active: boolean) => {
    setSessionActive(active);
    props.onSessionActiveChange?.(active);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.onSessionActiveChange]);

  const changeSound = useCallback((next: KeySound) => {
    setKeySound(next);
    setSound(next);
  }, []);

  // 记住上一次的经典题型：从跟打/组卷切回快速练词时要把 mode 换回经典模式，
  // 否则 scene 仍停在 typing/paper（scene 由 mode 派生），落地页永远不出现。
  const [lastClassicMode, setLastClassicMode] = useState<Mode>("translate");
  const selectScene = (next: "quick" | "typing" | "paper") => {
    player.stop();
    setMixed(false);
    if (next === "quick") {
      setShowLanding(true);
      setPractice(previous => ({
        mode: previous.mode === "typing" || previous.mode === "paper" ? lastClassicMode : previous.mode,
        round: previous.round + 1,
      }));
    } else {
      setShowLanding(false);
      setPractice(previous => ({ mode: next, round: previous.round + 1 }));
    }
  };
  const selectClassicMode = (next: Mode) => {
    player.stop();
    setMixed(false);
    setLastClassicMode(next);
    setShowLanding(false);
    setPractice(previous => ({ mode: next, round: previous.round + 1 }));
  };
  const startMixed = () => {
    player.stop();
    setMixed(true);
    setShowLanding(false);
    setPractice(previous => ({ mode: "dictation" as Mode, round: previous.round + 1 }));
  };
  const exitToLanding = () => {
    player.stop();
    setMixed(false);
    setShowLanding(true);
    setPractice(previous => ({ mode: previous.mode, round: previous.round + 1 }));
  };

  const mixedAvailable = Math.min(mixedPracticeRoundSize, landingCounts.perMode.dictation);
  // 组卷练习（PaperPractice）一期不加收藏星形：转发给它时剔除收藏 props。
  const { favoriteIds: _paperFavoriteIds, onToggleFavorite: _paperToggleFavorite, ...paperPracticeProps } = props;
  void _paperFavoriteIds;
  void _paperToggleFavorite;

  return (
    <>
      {!sessionActive && (
        <>
          {/* 详情开始面板不再显示选单元（落地页已选定）；跟打/组卷场景仍需范围条选单元。 */}
          {(scene !== "quick" || showLanding) && (
          <div className="panel practice-scope-bar">
            <UnitScopePicker
              collections={props.collections}
              cards={props.allCards}
              selected={props.collectionId}
              onSelect={props.onSelectCollection}
              prefixLabel="当前范围"
            />
            {scene === "quick" && showLanding && (
              <div className="practice-scope-segments" role="group" aria-label="练习范围">
                {practiceScopeOptions.map(option => (
                  <button
                    type="button"
                    key={option.value}
                    aria-pressed={scope === option.value}
                    onClick={() => setScope(option.value)}
                  >
                    {option.label}
                    <span className="practice-scope-count">{landingCounts.perScope[option.value]}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
          )}
          <div className="practice-scene-tabs" role="group" aria-label="练习场景">
            <button type="button" aria-pressed={scene === "quick"} onClick={() => selectScene("quick")}>
              <Zap size={16} aria-hidden="true" />快速练词
            </button>
            <button type="button" aria-pressed={scene === "typing"} onClick={() => selectScene("typing")}>
              <Keyboard size={16} aria-hidden="true" />跟打热身
            </button>
            <button type="button" aria-pressed={scene === "paper"} onClick={() => selectScene("paper")}>
              <FileText size={16} aria-hidden="true" />自由组卷
            </button>
          </div>
        </>
      )}
      {scene === "paper" ? <PaperPractice key={round} {...paperPracticeProps} sound={sound} onSessionActiveChange={handleSessionActive} />
        : scene === "typing" ? <TypingPractice key={round} cards={props.cards} speed={props.speed} sound={sound} onSoundChange={changeSound} onSessionActiveChange={handleSessionActive} onExit={exitToLanding} />
        : showLanding ? (
          <div className="practice-landing">
            <div className="practice-landing-head">
              <div className="practice-landing-title">
                <h3>专项题型练习</h3>
                <small>点击任意卡片进入该题型详情</small>
              </div>
              <section className="practice-smart-card" aria-label="智能混练">
                <span className="practice-smart-icon"><Sparkles size={18} aria-hidden="true" /></span>
                <div className="practice-smart-text">
                  <strong>智能混练 · 推荐</strong>
                  <small>混合听写 / 中译英 / 英译中 · 每轮 5 题</small>
                </div>
                <button type="button" className="practice-smart-start" disabled={mixedAvailable === 0} onClick={startMixed}>
                  一键开练 <ArrowRight size={15} aria-hidden="true" />
                </button>
              </section>
            </div>
            <div className="practice-mode-grid">
              {classicPracticeModes.map(item => {
                const meta = practiceModeCards[item];
                const count = landingCounts.perMode[item];
                return (
                  <button
                    type="button"
                    key={item}
                    className="practice-mode-card"
                    disabled={count === 0}
                    aria-label={`${practiceModeNames[item]}，${count} 题可练，进入详情`}
                    onClick={() => selectClassicMode(item)}
                  >
                    <span className="practice-mode-icon"><meta.Icon size={20} aria-hidden="true" /></span>
                    <span className="practice-mode-name">
                      {practiceModeNames[item]}<small>· {meta.tagline}</small>
                    </span>
                    <span className="practice-mode-desc">{meta.desc}</span>
                    <span className="practice-mode-count">{count} 题</span>
                  </button>
                );
              })}
            </div>
          </div>
        ) : <ReviewPractice key={`${round}:${scope}:${props.learnerId}`} {...props} mode={mode as Mode} scope={scope} sound={sound} progress={progress} mixed={mixed} autoStart={mixed} onExitSession={exitToLanding} onSoundChange={changeSound} onProgressRefresh={() => setProgressTick(n => n + 1)} onSessionActiveChange={handleSessionActive} />}
    </>
  );
}

function ReviewPractice({ cards, attempts, speed, onSaved, onError, favoriteIds, onToggleFavorite, mode, scope, sound, learnerId, progress, onProgressRefresh, initialCards, initialMode, onSessionActiveChange, mixed = false, autoStart = false, onExitSession, onSoundChange }: PracticeProps & {
  mode: Mode;
  scope: PracticeScope;
  sound: KeySound;
  learnerId?: string;
  progress?: ReviewProgressResponse;
  onProgressRefresh?: () => void;
  // R07 新词闭环：指定卡片（给定顺序）与单模式，不再按范围排序重排队列。
  initialCards?: Card[];
  initialMode?: Mode;
  // 智能混练：逐题按下标轮换听写/中译英/英译中（mixedModeForIndex），判分/保存按题目实际模式记账。
  mixed?: boolean;
  // 挂载后直接开练（混练一键开练用）；仅当队列非空时触发一次。
  autoStart?: boolean;
  // 练习页详情/答题态退出回落地页；未传时逐字保持原行为（独立调用点无退出钮）。
  onExitSession?: () => void;
  // 击键音效切换（专注头循环按钮）；未传不显示该按钮。
  onSoundChange?: (sound: KeySound) => void;
}) {
  const effectiveMode = initialMode ?? mode;
  const initialQueue = useMemo(
    () =>
      initialCards
        ? initialCards.filter((item) => !item.deleted && eligible(item, effectiveMode))
        : undefined,
    [initialCards, effectiveMode],
  );
  const [session, setSession] = useState<{ queue: Card[]; index: number; question?: QuestionPrompt; autoplay?: Promise<boolean>; results: PracticeOutcome[] }>();
  // 会话进行中（有待答题目）提升到 App 供专注隐藏导航；小结（无题目）与未开始时恢复。
  const sessionActive = Boolean(session?.question);
  const onSessionActiveChangeRef = useRef(onSessionActiveChange);
  onSessionActiveChangeRef.current = onSessionActiveChange;
  useEffect(() => {
    onSessionActiveChangeRef.current?.(sessionActive);
  }, [sessionActive]);
  useEffect(
    () => () => {
      onSessionActiveChangeRef.current?.(false);
    },
    [],
  );
  const [queueLimit, setQueueLimit] = useState(defaultPracticeQueueLimit);
  const resultsRef = useRef<PracticeOutcome[]>([]);
  const [reviewTime, setReviewTime] = useState(Date.now);
  useEffect(() => {
    if (session || scope !== "due") return;
    const update = () => setReviewTime(Date.now());
    update();
    const timer = window.setInterval(update, 30000);
    window.addEventListener("focus", update);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", update);
    };
  }, [session, scope]);
  useEffect(() => () => player.stop(), []);
  // 队列基线模式：混练以听写队列为基线（对全部卡片适用），逐题模式再按下标轮换。
  const queueMode: Mode = mixed ? "dictation" : effectiveMode;
  const buildBaseQueue = () =>
    initialQueue ?? studyQueueWithProgress(cards, attempts, queueMode, scope, progress, reviewTime);
  const available = useMemo(
    () => session ? [] : limitPracticeQueue(buildBaseQueue(), queueLimit),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [cards, attempts, queueMode, scope, session, progress, reviewTime, queueLimit, initialQueue],
  );
  const questionModeFor = (queueIndex: number, card: Card): Mode =>
    mixed ? mixedModeForIndex(queueIndex, card) : effectiveMode;
  const open = (queue: Card[], index: number) => {
    player.stop();
    const card = queue[index];
    const question = card && classicPrompt(card, questionModeFor(index, card));
    const autoplay = question?.mode === "dictation" && question.audioText
      ? playRecording(question.audioText, speed, "practice")
      : undefined;
    setSession({ queue, index, question, autoplay, results: resultsRef.current });
  };
  // 混练一键开练：挂载后直接以一轮 5 题开练（只触发一次，队列为空时停留在面板给提示）。
  const autoStartedRef = useRef(false);
  useEffect(() => {
    if (!autoStart || autoStartedRef.current || session) return;
    const baseQueue = buildBaseQueue();
    if (!baseQueue.length) return;
    autoStartedRef.current = true;
    prepareKeySound(sound);
    resultsRef.current = [];
    open(limitPracticeQueue(baseQueue, mixedPracticeRoundSize), 0);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoStart, cards, attempts, queueMode, scope, progress, reviewTime, initialQueue]);
  if (!session) return (
    <div className="panel practice">
      {onExitSession && (
        <button type="button" className="practice-detail-back" onClick={onExitSession}>
          <ArrowLeft size={14} aria-hidden="true" /> 返回模式选择
        </button>
      )}
      <div className="big-emoji">✏️</div>
      <h2>{mixed ? "智能混练" : modeNames[effectiveMode]}</h2>
      {effectiveMode === "word-order" && !mixed && <p className="muted">仅使用当前卡片库中由 2–40 个英文字母组成的单词。</p>}
      {mixed && <p className="muted">自动混合听写、中译英与英译中，每轮 5 题。</p>}
      <p>{available.length ? `本次 ${mixed ? Math.min(mixedPracticeRoundSize, available.length) : available.length} 题。先尝试回忆，再提交答案。`
        : initialQueue ? "刚才浏览的单词已不可用或不适用于该题型。" : "当前题型和范围没有可练习的卡片，可以切换题型、范围或卡片库。"}</p>
      {!mixed && (
        <p>
          <label>
            题数{" "}
            <select aria-label="练习题数" value={queueLimit} onChange={event => setQueueLimit(Number(event.currentTarget.value))}>
              {[5, 10, 20].map(n => <option key={n} value={n}>{n} 题</option>)}
            </select>
          </label>
        </p>
      )}
      <button className="primary" disabled={available.length === 0} onClick={() => {
        if (effectiveMode !== "order" && effectiveMode !== "word-order" || mixed) prepareKeySound(sound);
        resultsRef.current = [];
        open(limitPracticeQueue(buildBaseQueue(), mixed ? mixedPracticeRoundSize : queueLimit), 0);
      }}>开始练习</button>
    </div>
  );
  const { queue, index, question, autoplay, results } = session;
  if (!question) {
    const summary = summarizeSession(results);
    const retryQueue = [...new Map(summary.retry.map(r => [r.cardId, r.cardId])).keys()]
      .map(cardId => cards.find(card => card.id === cardId))
      .filter((card): card is Card => !!card && !card.deleted);
    return (
      <div className="panel practice">
        <div className="big-emoji">🌟</div>
        <h2>本轮练习完成</h2>
        <p>本轮完成 {summary.total} 题。答题记录已保存。</p>
        {summary.assessed > 0
          ? <p>独立答对 {summary.correct} / 已判定 {summary.assessed} 题{summary.assisted > 0 ? `，使用提示 ${summary.assisted} 题` : ""}。</p>
          : <p>暂无可判定成绩。</p>}
        {summary.different > 0 && <p>需核对表达 {summary.different} 题。</p>}
        {summary.typing > 0 && <p>跟打完成 {summary.typing} 题。</p>}
        {retryQueue.length > 0 && (
          <button type="button" className="primary" onClick={() => {
            resultsRef.current = [];
            open(retryQueue, 0);
          }}>再练这 {retryQueue.length} 道</button>
        )}{" "}
        <button type="button" onClick={() => {
          resultsRef.current = [];
          setSession(undefined);
          if (onExitSession) onExitSession();
          void sync().catch(() => {}).then(() => onProgressRefresh?.());
        }}>返回选择</button>
      </div>
    );
  }
  const questionMode = question.mode as Mode;
  const exitSession = () => {
    player.stop();
    setSession(undefined);
    onExitSession?.();
  };
  return (
    <>
      {onExitSession && (
        <div className="panel practice-focus-head">
          <button type="button" className="practice-focus-exit" onClick={exitSession}>
            <ArrowLeft size={15} aria-hidden="true" />退出
          </button>
          <div className="practice-focus-meta">
            <span>{mixed ? `智能混练 · ${modeNames[questionMode]}` : modeNames[questionMode]}</span>
            <div className="practice-progress-bar" aria-hidden="true">
              <span style={{ width: `${Math.round(((index + 1) / Math.max(1, queue.length)) * 100)}%` }} />
            </div>
          </div>
          <span className="practice-focus-count">第 {index + 1} / {queue.length} 题</span>
          {onSoundChange && (
            <button
              type="button"
              className="practice-sound-btn"
              aria-label={`击键音效：${sound === "off" ? "静音" : sound === "blue" ? "青轴" : "茶轴"}，点击切换`}
              title="击键音效，点击切换"
              onClick={() => onSoundChange(sound === "off" ? "blue" : sound === "blue" ? "brown" : "off")}
            >
              <Keyboard size={15} aria-hidden="true" />
              {sound === "off" ? "静音" : sound === "blue" ? "青轴" : "茶轴"}
            </button>
          )}
        </div>
      )}
      <PracticeQuestion key={index} {...{ question, speed, sound, autoplay, onError }}
        favorite={onToggleFavorite && question.cardId ? { favorited: !!favoriteIds?.has(question.cardId), word: queue[index]?.word, onToggle: onToggleFavorite } : undefined}
        hideHead={Boolean(onExitSession)}
        number={index + 1} total={queue.length} onNext={() => open(queue, index + 1)} onSubmit={async answer => {
          const card = queue[index];
          const result = gradeV2(card, answer.answer, answer.hint, answer.revealed, questionMode);
          const attemptId = crypto.randomUUID();
          await saveAttempt({ ...answer, id: attemptId, cardId: card.id, learnerId: learnerId || undefined, mode: questionMode, createdAt: new Date().toISOString(),
            result, ruleVersion: currentGradingRuleVersion });
          // 保存成功后才记入本轮小结；失败时由 PracticeQuestion 解锁并保留已填答案重试，不污染小结。
          resultsRef.current = [...resultsRef.current.filter(r => r.id !== attemptId), { id: attemptId, cardId: card.id, mode: questionMode, result }];
          setSession(prev => prev ? { ...prev, results: resultsRef.current } : prev);
          void onSaved()
            .then(() => sync().catch(() => {}))
            .then(() => onProgressRefresh?.())
            .catch(error => onError(String(error)));
          return classicFeedback(card, questionMode, result);
        }} />
    </>
  );
}
