import { useEffect, useState } from "react";
import { api } from "./db";

/** 每日数量设置的类型与范围（与后端校验保持一致）。 */
export interface DailyPlanSettingsValue {
  reviewLimit: number;
  newWordCount: number;
}

export const DAILY_REVIEW_LIMIT_RANGE = { min: 1, max: 50 };
export const DAILY_NEW_WORD_COUNT_RANGE = { min: 1, max: 30 };
export const DAILY_SETTINGS_DEFAULTS: DailyPlanSettingsValue = { reviewLimit: 8, newWordCount: 5 };

/** 校验单个数量是否为范围内的整数，返回中文错误文案（合法时为空串）。 */
export function validateDailyCount(
  value: number,
  range: { min: number; max: number },
  label: string,
): string {
  if (!Number.isInteger(value)) return `${label}须为整数`;
  if (value < range.min || value > range.max) return `${label}须为 ${range.min}~${range.max} 的整数`;
  return "";
}

/**
 * 家长在设置页按当前学习档案调整每日数量：今日复习题数上限（建议 10~15 题）与每日新词个数。
 * 切换学习档案时按 learnerId 重新加载，不串值；保存失败时保留服务端已存值并提示。
 */
export function DailyPlanSettings({
  learnerId,
  onSaved,
  onError,
}: {
  learnerId: string;
  onSaved?: (settings: DailyPlanSettingsValue) => void;
  onError?: (message: string) => void;
}) {
  const [reviewLimit, setReviewLimit] = useState(String(DAILY_SETTINGS_DEFAULTS.reviewLimit));
  const [newWordCount, setNewWordCount] = useState(String(DAILY_SETTINGS_DEFAULTS.newWordCount));
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [success, setSuccess] = useState("");

  useEffect(() => {
    let cancelled = false;
    setError("");
    setSuccess("");
    if (!learnerId) return;
    setLoading(true);
    void api<DailyPlanSettingsValue>(`/learners/${learnerId}/daily-settings`)
      .then((settings) => {
        if (cancelled) return;
        setReviewLimit(String(settings.reviewLimit ?? DAILY_SETTINGS_DEFAULTS.reviewLimit));
        setNewWordCount(String(settings.newWordCount ?? DAILY_SETTINGS_DEFAULTS.newWordCount));
      })
      .catch((err) => {
        if (!cancelled) onError?.(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [learnerId]);

  const handleSave = async (event: React.FormEvent) => {
    event.preventDefault();
    const nextReviewLimit = Number(reviewLimit);
    const nextNewWordCount = Number(newWordCount);
    const reviewError = validateDailyCount(nextReviewLimit, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限");
    const newWordError = validateDailyCount(nextNewWordCount, DAILY_NEW_WORD_COUNT_RANGE, "每日新词个数");
    const firstError = reviewError || newWordError;
    if (firstError) {
      setError(firstError);
      return;
    }
    setError("");
    setSaving(true);
    try {
      const settings = await api<DailyPlanSettingsValue>(`/learners/${learnerId}/daily-settings`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ reviewLimit: nextReviewLimit, newWordCount: nextNewWordCount }),
      });
      setReviewLimit(String(settings.reviewLimit));
      setNewWordCount(String(settings.newWordCount));
      setSuccess("每日学习数量已保存，将对之后新生成的今日计划与新词学习生效。");
      onSaved?.(settings);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      setError(message);
      onError?.(message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className="daily-plan-settings">
      <h3>每日学习数量</h3>
      <p className="muted">按当前学习档案设置；只影响之后新生成的今日计划与新词学习，已生成的不变。</p>
      <form className="card-form" onSubmit={handleSave}>
        <div className="daily-plan-grid">
          <label>
            今日复习题数上限
            <input
              name="dailyReviewLimit"
              type="number"
              inputMode="numeric"
              min={DAILY_REVIEW_LIMIT_RANGE.min}
              max={DAILY_REVIEW_LIMIT_RANGE.max}
              step={1}
              disabled={loading || saving}
              value={reviewLimit}
              onChange={(event) => setReviewLimit(event.target.value)}
            />
            <small className="auth-field-hint">建议 10~15 题（1~50）</small>
          </label>
          <label>
            每日新词个数
            <input
              name="dailyNewWordCount"
              type="number"
              inputMode="numeric"
              min={DAILY_NEW_WORD_COUNT_RANGE.min}
              max={DAILY_NEW_WORD_COUNT_RANGE.max}
              step={1}
              disabled={loading || saving}
              value={newWordCount}
              onChange={(event) => setNewWordCount(event.target.value)}
            />
            <small className="auth-field-hint">学生入口每天新词（1~30）</small>
          </label>
        </div>
        {error && <p className="notice" role="alert">{error}</p>}
        {success && <p className="auth-info" role="status">{success}</p>}
        <div className="actions">
          <button type="submit" className="primary" disabled={loading || saving || !learnerId}>
            {saving ? "正在保存…" : "保存每日数量"}
          </button>
        </div>
      </form>
    </section>
  );
}
