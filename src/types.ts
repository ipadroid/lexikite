export type Card = {
  deleted?: boolean;
  restore?: boolean;
  collectionId?: string;
  id: string;
  word: string;
  ipa: string;
  meaning: string;
  example: string;
  translation: string;
  type: "word" | "sentence";
  emoji: string;
  sortOrder?: number;
  answers?: string[] | null;
};
export type Collection = {
  deleted?: boolean;
  restore?: boolean;
  published?: boolean;
  sourceId?: string;
  courseSectionId?: string;
  unitCode?: string;
  sortOrder?: number;
  id: string;
  name: string;
  description: string;
  archived: boolean;
  labels?: string[];
  cardCount?: number;
};
export type Course = {
  deleted?: boolean;
  restore?: boolean;
  sourceId?: string;
  id: string;
  name: string;
  description?: string;
  publisher?: string;
  stage?: string;
  sortOrder?: number;
  archived?: boolean;
};
export type CourseSection = {
  deleted?: boolean;
  restore?: boolean;
  sourceId?: string;
  id: string;
  courseId: string;
  name: string;
  code?: string;
  description?: string;
  sortOrder: number;
  archived?: boolean;
  published?: boolean;
};
export type SessionMode = "parent" | "student";
export type LearnerRole = "child" | "self";
export type Learner = {
  id: string;
  userId: string;
  name: string;
  avatarOrColor: string;
  roleType: LearnerRole;
  archived: boolean;
  createdAt: string;
  updatedAt: string;
};
export type User = {
  id: string;
  username: string;
  displayName: string;
  email?: string;
  phone?: string;
  role: "admin" | "user";
  sessionMode?: SessionMode;
  activeLearnerId?: string;
};
export type PlatformAdmin = {
  id: string;
  username: string;
  displayName: string;
  role: "platform_admin";
};
export type Mode = "translate" | "en-to-zh" | "dictation" | "cloze" | "order" | "word-order";
export type Result =
  | "correct"
  | "assisted"
  | "revealed"
  | "incorrect"
  | "different";
export type Attempt = {
  id: string;
  cardId: string;
  learnerId?: string;
  mode: Mode;
  answer: string;
  hint: boolean;
  revealed: boolean;
  replays: number;
  durationMs: number;
  createdAt: string;
  result: Result;
  ruleVersion: number;
};
export type Speed = "normal" | "slow";
export type Media = {
  scope?: "shared" | "personal";
  id: string;
  text: string;
  speed: Speed;
  voice: string;
  source: string;
  format?: "wav" | "mp3";
  status: "queued" | "generating" | "ready" | "failed" | "interrupted";
  error?: string;
  url?: string;
  sha256?: string;
  bytes?: number;
};

export type AssignmentStatus =
  | "pending"
  | "in_progress"
  | "completed"
  | "overdue"
  | "withdrawn";

/** 统一统计口径（metricVersion=2）：different/typing 不入客观正确率分母；legacy* 为旧口径并存。 */
export type LearningMetrics = {
  answered: number;
  independentCorrect: number;
  assisted: number;
  incorrect: number;
  revealed: number;
  different: number;
  typingCompleted: number;
  assessed: number;
  independentAccuracy: number | null;
  legacyCorrect: number;
  legacyAccuracy: number | null;
  metricVersion: number;
};

export type AssignmentTarget = {
  id: string;
  assignmentId: string;
  learnerId: string;
  learnerName: string;
  avatarOrColor?: string;
  runId?: string;
  status: AssignmentStatus;
  totalQuestions: number;
  answeredCount: number;
  correctCount: number;
  accuracy: number;
  metrics?: LearningMetrics;
  startedAt?: string;
  completedAt?: string;
  updatedAt: string;
};

export type Assignment = {
  id: string;
  title: string;
  paperId: string;
  courseId?: string;
  courseSectionId?: string;
  collectionIds: string[];
  collectionNames: string[];
  dueAt?: string;
  examMode?: boolean;
  status: AssignmentStatus;
  withdrawn: boolean;
  withdrawnAt?: string;
  totalQuestions: number;
  createdAt: string;
  updatedAt: string;
  targets: AssignmentTarget[];
};

export type AssignmentMistake = {
  position: number;
  cardId: string;
  word: string;
  meaning: string;
  mode: Mode | "typing";
  answer: string;
  result: Result | "completed";
  reference: string;
};

export type AssignmentLearnerReport = {
  learnerId: string;
  learnerName: string;
  avatarOrColor?: string;
  status: AssignmentStatus;
  runId?: string;
  startedAt?: string;
  completedAt?: string;
  totalQuestions: number;
  answeredCount: number;
  correctCount: number;
  accuracy: number;
  metrics?: LearningMetrics;
  retryCount: number;
  mistakes: AssignmentMistake[];
};

export type AssignmentReportSummary = {
  totalLearners: number;
  completedCount: number;
  inProgressCount: number;
  pendingCount: number;
  overdueCount: number;
  withdrawnCount: number;
  averageAccuracy: number;
  averageIndependentAccuracy?: number | null;
  legacyAverageAccuracy?: number | null;
  metrics?: LearningMetrics;
};

export type AssignmentReport = {
  assignment: Assignment;
  summary: AssignmentReportSummary;
  learners: AssignmentLearnerReport[];
};

export type CoverageMetrics = {
  totalCards: number;
  practicedCards: number;
  masteredCards: number;
  coveragePercent: number;
  masteryPercent: number;
  completed: boolean;
};

export type UnitCoverageNode = CoverageMetrics & {
  collectionId: string;
  name: string;
  unitCode?: string;
  sortOrder: number;
  courseSectionId?: string;
};

export type SectionCoverageNode = CoverageMetrics & {
  sectionId: string;
  courseId: string;
  name: string;
  code?: string;
  sortOrder: number;
  units: UnitCoverageNode[];
};

export type CourseCoverageNode = CoverageMetrics & {
  courseId: string;
  name: string;
  publisher?: string;
  stage?: string;
  sortOrder: number;
  sections: SectionCoverageNode[];
};

export type CourseCoverageReport = {
  learnerId: string;
  learnerName: string;
  courses: CourseCoverageNode[];
  unassigned: UnitCoverageNode[];
};

export type ReviewOutcome = "pending" | "retained" | "improved" | "needs_support";

export type ReviewSource = "" | "assignment" | "practice";

export type ReviewTodayItem = {
  cardId: string;
  mode: Mode;
  collectionId: string;
  prevResult: string;
  prevStage: number;
  prevAttemptAt: string;
  dueDate: string;
  overdueDays: number;
  reason: string;
  card: Card | null;
  collectionName: string;
  unavailable: boolean;
  completed: boolean;
  firstResult: string;
  firstAttemptAt: string;
  source: ReviewSource;
  outcome: ReviewOutcome;
  retriedCorrect: boolean;
  stage: number;
  stageAdvanced: boolean;
  nextDueDate: string;
  nextReviewLabel: string;
};

export type ReviewSummary = {
  total: number;
  completed: number;
  remaining: number;
  completedViaAssignment: number;
  retained: number;
  improved: number;
  needsSupport: number;
  needsSupportRetriedCorrect: number;
  allCompleted: boolean;
  headline: string;
};

export type ReviewShortTermRetry = {
  card: Card;
  mode: Mode;
  collectionName: string;
  lastResult: string;
  readyAt: string;
  isReady: boolean;
};

export type ReviewTodayResponse = {
  planDate: string;
  timezone: string;
  schedulerVersion: string;
  items: ReviewTodayItem[];
  summary: ReviewSummary;
  shortTermRetries: ReviewShortTermRetry[];
};

export type ReviewModeProgress = {
  mode: Mode;
  stage: number;
  masteryLabel: string;
  dueDate: string;
  dueAt: string;
  isDueToday: boolean;
  inTodayPlan: boolean;
  overdueDays: number;
  lastResult: string;
  lastAttemptAt: string;
  nextReviewLabel: string;
  detailNote: string;
  // ladder_v2 附加字段（V1 时缺省/false）；旧客户端可忽略。
  needsRetry?: boolean;
  retryAt?: string;
  needsReview?: boolean;
};

export type ReviewCardProgress = {
  cardId: string;
  collectionId: string;
  modes: ReviewModeProgress[];
};

export type ReviewProgressCounts = {
  totalCards: number;
  duePairs: number;
  dueCards: number;
  todayPlanCount: number;
  masteredPairs: number;
  learningPairs: number;
  unlearnedPairs: number;
};

export type ReviewProgressResponse = {
  planDate: string;
  timezone: string;
  schedulerVersion: string;
  counts: ReviewProgressCounts;
  items: ReviewCardProgress[];
};
