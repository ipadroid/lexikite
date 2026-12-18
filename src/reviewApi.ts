import { api } from "./db";
import type { ReviewProgressResponse, ReviewTodayResponse } from "./types";

/**
 * 获取指定学习档案的今日复习计划、完成进度与短时纠错列表。
 */
export function fetchDailyReviewToday(
  learnerId: string,
  signal?: AbortSignal,
): Promise<ReviewTodayResponse> {
  const params = new URLSearchParams();
  if (learnerId) params.set("learnerId", learnerId);
  const query = params.toString();
  return api<ReviewTodayResponse>(
    `/review/today${query ? `?${query}` : ""}`,
    signal ? { signal } : undefined,
  );
}

/**
 * 获取指定学习档案（及可选卡片库范围）的统一记忆曲线巩固进度。
 */
export function fetchReviewProgress(
  learnerId: string,
  collectionId?: string,
  signal?: AbortSignal,
): Promise<ReviewProgressResponse> {
  const params = new URLSearchParams();
  if (learnerId) params.set("learnerId", learnerId);
  if (collectionId) params.set("collectionId", collectionId);
  const query = params.toString();
  return api<ReviewProgressResponse>(
    `/review/progress${query ? `?${query}` : ""}`,
    signal ? { signal } : undefined,
  );
}
