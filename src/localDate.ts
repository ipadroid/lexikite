/**
 * 将本地日期边界转换为 UTC RFC3339 时间范围，避免跨时区日期筛选偏移。
 */
export function localDateBoundToISO(dateText: string, endOfDay: boolean): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(dateText.trim());
  if (!match) return "";
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const date = endOfDay
    ? new Date(year, month - 1, day, 23, 59, 59, 999)
    : new Date(year, month - 1, day, 0, 0, 0, 0);
  if (Number.isNaN(date.getTime())) return "";
  const iso = date.toISOString();
  return endOfDay ? iso.replace(/999Z$/, "999999999Z") : iso;
}

/**
 * 某时刻在指定时区下的自然日键（YYYY-MM-DD），供「今日完成」按服务端时区口径计数，
 * 而非浏览器本地日期。timeZone 缺省（或非法，Intl 抛错时）回退浏览器本地时区；
 * 时间戳非法时返回 ""（调用方应跳过该条，不得误计）。
 */
export function dateKeyInTimeZone(
  value: string | number | Date,
  timeZone?: string,
): string {
  const time = value instanceof Date ? value.getTime() : typeof value === "number" ? value : Date.parse(value);
  if (!Number.isFinite(time)) return "";
  const parts = (tz?: string) => {
    const fields = new Intl.DateTimeFormat("en-CA", {
      timeZone: tz,
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
    }).formatToParts(time);
    const part = (type: string) => fields.find((f) => f.type === type)?.value ?? "";
    return `${part("year")}-${part("month")}-${part("day")}`;
  };
  try {
    return parts(timeZone);
  } catch {
    return parts(undefined);
  }
}

/** 按服务端时区「今日」计数：createdAt 在此时区下与 now 同自然日的条目数。 */
export function countAttemptsToday(
  attempts: readonly { createdAt: string }[],
  now: number = Date.now(),
  timeZone?: string,
): number {
  const todayKey = dateKeyInTimeZone(now, timeZone);
  if (!todayKey) return 0;
  return attempts.filter((attempt) => dateKeyInTimeZone(attempt.createdAt, timeZone) === todayKey).length;
}
