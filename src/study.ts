import type {
  Attempt,
  Card,
  Mode,
  Result,
  ReviewModeProgress,
  ReviewProgressResponse,
} from "./types";
// 注：自主练习队列排序只用本文件的优先级键 + stableQueueKey 破平；
// collections.sortCardsByEnglish（卡片库等展示路径）语义保持不变，不在此引用。

export const modeNames: Record<Mode, string> = {
  translate: "中译英",
  "en-to-zh": "英译中",
  dictation: "听写",
  cloze: "句子填空",
  order: "句子排序",
  "word-order": "单词排序",
};
export function normalizeAnswer(value: string) {
  return value
    .trim()
    .toLowerCase()
    .replace(/[’‘]/g, "'")
    .replace(/[.!?。！？]+$/, "")
    .trim()
    .replace(/\s+/g, " ");
}
function normalizeChineseAnswer(value: string) {
  return value.toLowerCase().replace(/[\p{White_Space}，,。.!！?？、；;：:]/gu, "");
}
export function chineseAnswers(card: Card) {
  if (card.type === "sentence") return [card.meaning];
  const senses = card.meaning.split(/[\r\n，,、；;/]+/)
    .map(sense => sense.trim().replace(/^(?:[a-z]{1,8}\.\p{White_Space}*)+/iu, "").trim())
    .filter(Boolean);
  return [...senses, card.meaning];
}
/** 历史判分语义（V1）：仅用于历史作答与显式 V1 版本；新代码使用 gradeVersion/gradeV2。 */
export function gradeV1(
  card: Card,
  answer: string,
  hint: boolean,
  revealed: boolean,
  mode: Mode = "translate",
): Result {
  if (revealed) return "revealed";
  const chinese = mode === "en-to-zh";
  const normalize = chinese ? normalizeChineseAnswer : normalizeAnswer;
  const actual = normalize(answer);
  const accepted = chinese ? chineseAnswers(card) : [card.word, ...(card.answers ?? [])];
  const correct =
    actual !== "" &&
    accepted.some(candidate => normalize(candidate) === actual);
  if (correct) return hint ? "assisted" : "correct";
  return card.type === "sentence" ? "different" : "incorrect";
}

/** grade 为 V1 兼容入口，保留既有调用点语义；新作答应使用 gradeVersion(card, ..., 2)。 */
export function grade(
  card: Card,
  answer: string,
  hint: boolean,
  revealed: boolean,
  mode: Mode = "translate",
): Result {
  return gradeV1(card, answer, hint, revealed, mode);
}

export const gradingRuleVersionV1 = 1;
export const gradingRuleVersionV2 = 2;
/** 新作答默认使用的判分版本。 */
export const currentGradingRuleVersion = gradingRuleVersionV2;

const compoundPOS = /^(?:[a-z]{1,8}\.(?:\s*[&/]\s*[a-z]{1,8}\.)*\s*)+/iu;
// 仅句子翻译题中无歧义展开；he's/it's 等可能多义的缩写不展开。
const contractions: Readonly<Record<string, string>> = {
  "i'm": "i am", "you're": "you are", "we're": "we are", "they're": "they are",
  "don't": "do not", "doesn't": "does not", "didn't": "did not", "can't": "cannot",
  "won't": "will not", "isn't": "is not", "aren't": "are not",
};

export function normalizeEnglishV2(value: string, allowContractions: boolean) {
  let s = value.trim().toLowerCase().replace(/[’‘]/g, "'").replace(/[.。]+$/, "");
  if (allowContractions) s = s.replace(/,/g, " ");
  return s.split(/\s+/u).filter(Boolean)
    .map(w => allowContractions && Object.prototype.hasOwnProperty.call(contractions, w) ? contractions[w] : w)
    .join(" ");
}

/**
 * V2 中文候选：先按主要分隔符拆义，再整体清除复合词性前缀，最后按 / 拆项。
 * 不删除括号内容：括号限定可能改变意义，由题面完整释义作为候选保留。
 */
export function chineseAnswersV2(card: Card) {
  if (card.type !== "word") return [card.meaning];
  return [card.meaning, ...card.meaning.split(/[\r\n，,、；;]+/u)
    .flatMap(sense => sense.trim().replace(compoundPOS, "").split("/"))
    .map(s => s.trim()).filter(Boolean)];
}

export function gradeV2(
  card: Card,
  answer: string,
  hint: boolean,
  revealed: boolean,
  mode: Mode = "translate",
): Result {
  if (revealed) return "revealed";
  const normalize = mode === "en-to-zh"
    ? normalizeChineseAnswer
    : (s: string) => normalizeEnglishV2(s, card.type === "sentence" && mode === "translate");
  const accepted = mode === "en-to-zh" ? chineseAnswersV2(card) : [card.word, ...(card.answers ?? [])];
  const actual = normalize(answer);
  const correct = actual !== "" && accepted.some(s => normalize(s) === actual);
  if (correct) return hint ? "assisted" : "correct";
  return card.type === "sentence" ? "different" : "incorrect";
}

/** 按明确版本分发判分；未知版本抛错，与 Go gradeVersion 对齐。 */
export function gradeVersion(
  card: Card,
  answer: string,
  hint: boolean,
  revealed: boolean,
  mode: Mode = "translate",
  version: number,
): Result {
  if (version === gradingRuleVersionV1) return gradeV1(card, answer, hint, revealed, mode);
  if (version === gradingRuleVersionV2) return gradeV2(card, answer, hint, revealed, mode);
  throw new Error(`不支持的判分规则版本: ${version}`);
}
const day = 86400000;
export function indexProgress(attempts: Attempt[]) {
  const groups = new Map<string, Map<Mode, Attempt[]>>();
  for (const attempt of new Map(attempts.map(record => [record.id, record])).values()) {
    const modes = groups.get(attempt.cardId) ?? new Map<Mode, Attempt[]>();
    groups.set(attempt.cardId, modes);
    const records = modes.get(attempt.mode) ?? [];
    records.push(attempt);
    modes.set(attempt.mode, records);
  }
  const index = new Map<string, Map<Mode, ReturnType<typeof summarizeProgress>>>();
  for (const [id, modes] of groups) {
    index.set(id, new Map(Array.from(modes, ([mode, records]) => [mode, summarizeProgress(records)])));
  }
  const empty = summarizeProgress([]);
  return (id: string, mode: Mode) => index.get(id)?.get(mode) ?? empty;
}

export function progressFor(cardId: string, mode: Mode, attempts: Attempt[]) {
  return indexProgress(attempts)(cardId, mode);
}

function summarizeProgress(records: Attempt[]) {
  records.sort((left, right) =>
    Date.parse(left.createdAt) - Date.parse(right.createdAt) || left.id.localeCompare(right.id),
  );
  let stage = 0,
    due = 0,
    qualifiedAt = 0;
  for (const attempt of records) {
    const when = Date.parse(attempt.createdAt);
    if (attempt.result !== "correct") {
      stage = 0;
      due = when + 10 * 60000;
      qualifiedAt = 0;
      continue;
    }
    if (!qualifiedAt || when - qualifiedAt >= 20 * 3600000) {
      stage = Math.min(stage + 1, 4);
      qualifiedAt = when;
      due = when + [1, 3, 7, 14][stage - 1] * day;
    }
  }
  return {
    stage,
    due,
    last: records[records.length - 1],
    status:
      records.length === 0
        ? "未学习"
        : stage >= 3
          ? "已巩固"
          : stage === 0
            ? "学习中"
            : "待巩固",
  };
}
export function clozePrompt(card: Card) {
  if (card.type !== "word" || !card.example) return "";
  const escaped = card.word.replace(/[.*+?^$\{\}()|[\]\\]/g, "\\$&");
  const pattern = new RegExp("\\b" + escaped + "\\b", "gi");
  return pattern.test(card.example)
    ? card.example.replace(pattern, "_____")
    : "";
}
export function eligible(card: Card, mode: Mode) {
  if (mode === "en-to-zh") return normalizeChineseAnswer(card.meaning) !== "";
  if (mode === "word-order")
    return card.type === "word" && /^[a-z]{2,40}$/i.test(card.word);
  return mode === "order"
    ? card.type === "sentence"
    : mode === "cloze"
      ? Boolean(clozePrompt(card))
      : true;
}
/**
 * 稳定种子次序键（纯函数）：FNV-1a 32 位哈希 + 雪崩尾混，输出无符号 32 位整数。
 * 只依赖入参（种子字符串与 cardId），同输入恒同输出，不用 Math.random 或系统时钟；
 * 种子按日变化（默认由调用方注入或函数内取本地日期）即可实现“同日稳定、跨日重排”。
 */
export function stableQueueKey(seed: string, cardId: string): number {
  let hash = 0x811c9dc5;
  const input = `${seed}\u0000${cardId}`;
  for (let index = 0; index < input.length; index++) {
    hash ^= input.charCodeAt(index);
    hash = Math.imul(hash, 0x01000193);
  }
  hash ^= hash >>> 16;
  hash = Math.imul(hash, 0x85ebca6b);
  hash ^= hash >>> 13;
  hash = Math.imul(hash, 0xc2b2ae35);
  hash ^= hash >>> 16;
  return hash >>> 0;
}

/** 默认队列种子：now 的本地日期（YYYY-MM-DD）。会话内同一天稳定，跨天才变化。 */
function defaultQueueSeed(now: number): string {
  const date = new Date(now);
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const dayOfMonth = String(date.getDate()).padStart(2, "0");
  return `${date.getFullYear()}-${month}-${dayOfMonth}`;
}

/**
 * 最近作答时间（毫秒）：缺失/不可解析按最久（-Infinity）口径。
 * 已学卡无时间无法证明近期练过，按最需要复习处理并排在最前，避免坏数据永久沉底被截断挤出；
 * 真正未学（无 last 记录）走“未学新卡”桶，不受此口径影响。
 */
function attemptTimeMs(value: string | undefined): number {
  if (!value) return Number.NEGATIVE_INFINITY;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : Number.NEGATIVE_INFINITY;
}

function compareOrderedNumbers(left: number, right: number): number {
  return left < right ? -1 : left > right ? 1 : 0;
}

/** 种子键定序；键碰撞时以 cardId 编码序作最终兜底，保证全序确定（不按英文词序）。 */
function compareBySeedThenId(left: Card, right: Card, seed: string): number {
  const byKey = stableQueueKey(seed, left.id) - stableQueueKey(seed, right.id);
  if (byKey !== 0) return byKey;
  return left.id < right.id ? -1 : left.id > right.id ? 1 : 0;
}

/**
 * 教材序键：显式正数 sortOrder 升序在前、未指定（0/缺失/无效）其后，
 * 与 collections.compareCardsByEnglish 的既有展示口径一致（0 在此为“未指定”而非首位）；
 * 同序以种子破平。导入卡片由服务端按序分配正数 sortOrder，手动加卡可留空。
 */
function textbookOrderOf(card: Card): number {
  const order = card.sortOrder ?? 0;
  return Number.isFinite(order) && order > 0 ? order : Number.POSITIVE_INFINITY;
}

function sortByTextbookOrder(cards: Card[], seed: string): Card[] {
  return [...cards].sort((left, right) => {
    const byOrder = compareOrderedNumbers(textbookOrderOf(left), textbookOrderOf(right));
    return byOrder !== 0 ? byOrder : compareBySeedThenId(left, right, seed);
  });
}

function localOverdueDays(due: number, now: number): number {
  return Math.max(0, Math.floor((now - due) / day));
}

interface DueQueueItem {
  card: Card;
  overdueDays: number;
  lastAttemptAtMs: number;
}

/** due 旧卡排序：overdueDays 降序 → lastAttemptAt 最久优先 → 种子破平 → cardId 定序。 */
function compareDueOld(left: DueQueueItem, right: DueQueueItem, seed: string): number {
  return (
    right.overdueDays - left.overdueDays ||
    compareOrderedNumbers(left.lastAttemptAtMs, right.lastAttemptAtMs) ||
    compareBySeedThenId(left.card, right.card, seed)
  );
}

/**
 * 本地降级路径的自主练习队列（无后端进度时）：
 * - due：已学且到期卡按 overdueDays 降序、lastAttemptAt 最久、种子破平；未学新卡按教材序跟在其后；
 * - mistakes：按 lastAttemptAt 最久优先（时间缺失/不可解析视为最久）、种子破平；
 * - all：按教材序。资格过滤（eligible 与各 scope 成员判定）与原实现一致，仅替换排序键。
 * seed 可选：缺省以 now 的本地日期为种子（同日稳定、跨日变化）。
 */
export function studyQueue(
  cards: Card[],
  attempts: Attempt[],
  mode: Mode,
  scope: "due" | "all" | "mistakes",
  now = Date.now(),
  seed?: string,
) {
  const queueSeed = seed ?? defaultQueueSeed(now);
  const progress = indexProgress(attempts);
  const items = cards
    .filter(card => eligible(card, mode))
    .map(card => ({ card, progress: progress(card.id, mode) }));

  if (scope === "all") {
    return sortByTextbookOrder(items.map(item => item.card), queueSeed);
  }

  if (scope === "mistakes") {
    return items
      .filter(item => item.progress.last && item.progress.last.result !== "correct")
      .sort((left, right) =>
        compareOrderedNumbers(
          attemptTimeMs(left.progress.last?.createdAt),
          attemptTimeMs(right.progress.last?.createdAt),
        ) || compareBySeedThenId(left.card, right.card, queueSeed),
      )
      .map(item => item.card);
  }

  const dueOld: DueQueueItem[] = [];
  const unlearnedNew: Card[] = [];
  for (const item of items) {
    const last = item.progress.last;
    if (!last) {
      unlearnedNew.push(item.card);
    } else if (item.progress.due <= now) {
      dueOld.push({
        card: item.card,
        overdueDays: localOverdueDays(item.progress.due, now),
        lastAttemptAtMs: attemptTimeMs(last.createdAt),
      });
    }
  }
  dueOld.sort((left, right) => compareDueOld(left, right, queueSeed));
  return [
    ...dueOld.map(item => item.card),
    ...sortByTextbookOrder(unlearnedNew, queueSeed),
  ];
}

/**
 * 将后端 /api/review/progress 响应索引为 cardId -> mode -> 进度条目，方便按需查询。
 */
export function indexReviewProgress(
  progress?: ReviewProgressResponse | null,
): Map<string, Map<Mode, ReviewModeProgress>> {
  const map = new Map<string, Map<Mode, ReviewModeProgress>>();
  if (!progress) return map;
  for (const item of progress.items) {
    const modeMap = new Map<Mode, ReviewModeProgress>();
    for (const modeEntry of item.modes) {
      modeMap.set(modeEntry.mode, modeEntry);
    }
    map.set(item.cardId, modeMap);
  }
  return map;
}

/**
 * 短时重试尚未到点（retryAt 在未来）时，该条目不进 due 队列。
 * 与服务端口径一致：ladder_v2 的 needsRetry 条目有绝对时间 RetryAt，
 * 未到点时只在 shortTermRetries 呈现、不进普通到期计划。
 * needsRetry 显式 false 视为已清除重试（即便带有残留 retryAt 也不过滤）；
 * needsRetry 缺省（旧后端字段缺失）且 retryAt 在未来时按待重试处理。
 */
export function hasPendingShortRetry(
  progress: Pick<ReviewModeProgress, "needsRetry" | "retryAt">,
  now: number,
): boolean {
  if (progress.needsRetry === false) return false;
  if (!progress.retryAt) return false;
  const retryAt = Date.parse(progress.retryAt);
  return Number.isFinite(retryAt) && retryAt > now;
}

/**
 * 结合后端统一记忆曲线进度生成自由练习队列：
 * - 无后端数据时平滑降级为本地 studyQueue（同一排序语义，seed 缺省同日稳定）；
 * - scope === "due" 时严格以后端 isDueToday 判定已学卡片是否到期，未学新卡仍保留；
 *   短时重试未到点（needsRetry 且 retryAt 在未来）的条目排除在 due 队列外；
 * - 已到期旧卡排在未学新卡前面：overdueDays 降序 → lastAttemptAt 最久优先 → 种子破平；
 *   未学新卡与 scope === "all" 按教材序（正数 sortOrder 升序在前、未指定在后，同序种子破平）；
 * - scope === "mistakes" 按 lastAttemptAt 最久优先（缺失/不可解析视为最久）→ 种子破平。
 * 资格过滤口径与原实现一致，仅排序键变更；seed 为可选参数，缺省以 now 的本地日期为种子，
 * 故现有调用方（App.tsx 两处不传种子）签名不变即可获得同日稳定、跨日变化的队列。
 */
export function studyQueueWithProgress(
  cards: Card[],
  attempts: Attempt[],
  mode: Mode,
  scope: "due" | "all" | "mistakes",
  progress?: ReviewProgressResponse | null,
  now = Date.now(),
  seed?: string,
): Card[] {
  if (!progress) {
    return studyQueue(cards, attempts, mode, scope, now, seed);
  }
  const queueSeed = seed ?? defaultQueueSeed(now);
  const progressMap = indexReviewProgress(progress);
  const localProgress = indexProgress(attempts);
  const eligibleCards = cards.filter(card => eligible(card, mode));

  if (scope === "all") {
    return sortByTextbookOrder(eligibleCards, queueSeed);
  }

  if (scope === "mistakes") {
    const mistakeItems = eligibleCards.flatMap((card) => {
      const remote = progressMap.get(card.id)?.get(mode);
      if (remote) {
        return remote.lastResult !== "" && remote.lastResult !== "correct"
          ? [{ card, lastAttemptAtMs: attemptTimeMs(remote.lastAttemptAt) }]
          : [];
      }
      const local = localProgress(card.id, mode);
      return local.last && local.last.result !== "correct"
        ? [{ card, lastAttemptAtMs: attemptTimeMs(local.last.createdAt) }]
        : [];
    });
    mistakeItems.sort(
      (left, right) =>
        compareOrderedNumbers(left.lastAttemptAtMs, right.lastAttemptAtMs) ||
        compareBySeedThenId(left.card, right.card, queueSeed),
    );
    return mistakeItems.map(item => item.card);
  }

  const dueOld: DueQueueItem[] = [];
  const unlearnedNew: Card[] = [];

  for (const card of eligibleCards) {
    const remote = progressMap.get(card.id)?.get(mode);
    if (remote) {
      const isUnlearned = !remote.lastAttemptAt && !remote.lastResult;
      if (isUnlearned) {
        unlearnedNew.push(card);
      } else if (remote.isDueToday && !hasPendingShortRetry(remote, now)) {
        dueOld.push({
          card,
          overdueDays: Number.isFinite(remote.overdueDays) ? remote.overdueDays : 0,
          lastAttemptAtMs: attemptTimeMs(remote.lastAttemptAt),
        });
      }
      continue;
    }
    // 对尚未出现在后端快照中的本地新增卡片，降级用本地作答记录判断
    const local = localProgress(card.id, mode);
    const last = local.last;
    if (!last) {
      unlearnedNew.push(card);
    } else if (local.due <= now) {
      dueOld.push({
        card,
        overdueDays: localOverdueDays(local.due, now),
        lastAttemptAtMs: attemptTimeMs(last.createdAt),
      });
    }
  }

  dueOld.sort((left, right) => compareDueOld(left, right, queueSeed));

  return [
    ...dueOld.map(item => item.card),
    ...sortByTextbookOrder(unlearnedNew, queueSeed),
  ];
}

const classicModes = Object.keys(modeNames) as Mode[];

/**
 * 返回某张卡片适用的全部经典题型（过滤掉不适用题型，例如单词不显示句子排序）。
 */
export function eligibleModesForCard(card: Card): Mode[] {
  return classicModes.filter(mode => eligible(card, mode));
}

/**
 * 生成卡片巩固进度列表所需的正交状态条目：
 * 优先使用后端统一进度，离线或卡片未入库时平滑降级到本地作答统计，并始终过滤不适用题型。
 */
export function buildCardProgressEntries(
  card: Card,
  progressMap: Map<string, Map<Mode, ReviewModeProgress>> | undefined,
  localProgress: ReturnType<typeof indexProgress>,
  now = Date.now(),
): ReviewModeProgress[] {
  const remoteCard = progressMap?.get(card.id);
  const nowDate = new Date(now);
  const todayStart = new Date(
    nowDate.getFullYear(),
    nowDate.getMonth(),
    nowDate.getDate(),
  ).getTime();

  return eligibleModesForCard(card).map((mode) => {
    const remote = remoteCard?.get(mode);
    if (remote) return remote;

    const local = localProgress(card.id, mode);
    if (!local.last) {
      return {
        mode,
        stage: 0,
        masteryLabel: "未学习",
        dueDate: "",
        dueAt: "",
        isDueToday: false,
        inTodayPlan: false,
        overdueDays: 0,
        lastResult: "",
        lastAttemptAt: "",
        nextReviewLabel: "未学习",
        detailNote: "",
      };
    }

    const dueDateObj = new Date(local.due);
    const dueStart = new Date(
      dueDateObj.getFullYear(),
      dueDateObj.getMonth(),
      dueDateObj.getDate(),
    ).getTime();
    const diffDays = Math.round((dueStart - todayStart) / day);
    const isDueToday = diffDays <= 0;
    const overdueDays = Math.max(0, -diffDays);
    const nextReviewLabel =
      diffDays <= 0 ? "今天复习" : diffDays === 1 ? "明天复习" : `${diffDays} 天后`;
    const dueDate = `${dueDateObj.getFullYear()}-${String(dueDateObj.getMonth() + 1).padStart(2, "0")}-${String(dueDateObj.getDate()).padStart(2, "0")}`;
    const baseNote =
      local.last.result === "correct"
        ? "上次独立答对，按间隔复测"
        : local.last.hint || local.last.revealed || local.last.result === "assisted" || local.last.result === "revealed"
          ? "上次用了提示，再试一次"
          : "上次答错了，再试一次巩固记忆";

    return {
      mode,
      stage: local.stage,
      masteryLabel: local.status,
      dueDate,
      dueAt: new Date(local.due).toISOString(),
      isDueToday,
      inTodayPlan: false,
      overdueDays,
      lastResult: local.last.result,
      lastAttemptAt: local.last.createdAt,
      nextReviewLabel,
      detailNote: overdueDays > 0 ? `${baseNote}，已逾期 ${overdueDays} 天` : baseNote,
    };
  });
}
export function shuffle<T>(values: T[]) {
  const result = [...values];
  for (let index = result.length - 1; index > 0; index--) {
    const next = Math.floor(Math.random() * (index + 1));
    [result[index], result[next]] = [result[next], result[index]];
  }
  return result;
}
export function orderTokens(card: Card, mode: Mode) {
  const original =
    mode === "word-order" ? Array.from(card.word) : card.word.split(/\s+/);
  const tokens = shuffle(original);
  // Do not give the answer away when a random shuffle happens to keep its order.
  if (tokens.join("\u0000") === original.join("\u0000")) {
    const different = tokens.findIndex((token) => token !== tokens[0]);
    if (different > 0)
      [tokens[0], tokens[different]] = [tokens[different], tokens[0]];
  }
  return tokens;
}
export function assembleTokens(
  tokens: string[],
  selected: number[],
  mode: Mode,
) {
  return selected
    .map((index) => tokens[index])
    .join(mode === "word-order" ? "" : " ");
}
