import { useCallback, useEffect, useRef, useState } from "react";
import { api, captureScope, isCurrentScope, post, StaleScopeError } from "../../db";
import {
  favoriteIdsFromList,
  toggleFavoriteId,
  withFavoriteState,
  type CardFavoriteItem,
} from "./cardFavoritesModel";

export type CardFavoriteToggleResult = { cardId: string; favorited: boolean };

const EMPTY_IDS: ReadonlySet<string> = new Set();

/**
 * 当前学习档案的卡片收藏状态（App 级持有，沿用 App 按档案加载服务端状态的既有惯例，
 * 与 attemptSnapshot/dailyNewWordCount 同一挂载点）：档案切换即清空重拉，不串值；
 * 点击先乐观翻转，POST 成功以服务端权威状态为准，失败回滚并经 onError 提示，不假成功、不做离线队列。
 */
export function useCardFavorites(learnerId: string, onError: (message: string) => void) {
  const [favoriteIds, setFavoriteIdsState] = useState<ReadonlySet<string>>(EMPTY_IDS);
  const [loadedLearnerId, setLoadedLearnerId] = useState("");
  const favoriteIdsRef = useRef<ReadonlySet<string>>(EMPTY_IDS);
  // toggle 代次：加载响应返回时若期间发生过点击，说明列表已过期，重新拉取而非覆盖乐观/权威结果。
  const toggleGenRef = useRef(0);
  const onErrorRef = useRef(onError);
  onErrorRef.current = onError;
  const applyIds = useCallback((next: ReadonlySet<string>) => {
    favoriteIdsRef.current = next;
    setFavoriteIdsState(next);
  }, []);

  useEffect(() => {
    // 切换档案先清空，避免新档案首帧沿用旧档案星形状态。
    applyIds(EMPTY_IDS);
    setLoadedLearnerId("");
    if (!learnerId) return;
    let active = true;
    // 冷启动时作用域确立（configureSession）会使首个请求以 StaleScopeError 作废，
    // 此时以当次最新作用域重试（上限 3 次），避免收藏永远停在未加载态；档案已切换则由 cleanup 作废。
    const load = async (attempt: number): Promise<void> => {
      const scope = captureScope();
      const genAtStart = toggleGenRef.current;
      try {
        const data = await api<{ items: CardFavoriteItem[] }>(`/learners/${learnerId}/favorites`, {}, scope);
        if (!active || !isCurrentScope(scope)) return;
        if (toggleGenRef.current !== genAtStart && attempt < 3) {
          await load(attempt + 1);
          return;
        }
        applyIds(favoriteIdsFromList(data.items ?? []));
        setLoadedLearnerId(learnerId);
      } catch (error) {
        if (active && error instanceof StaleScopeError && attempt < 3) {
          await load(attempt + 1);
          return;
        }
        // 加载失败不打扰主流程：收藏状态保持为空（星形按未收藏渲染），下次切换档案重试。
      }
    };
    void load(0);
    return () => {
      active = false;
    };
  }, [learnerId, applyIds]);

  const toggleFavorite = useCallback(
    (cardId: string) => {
      if (!learnerId || !cardId) return;
      const scope = captureScope();
      if (!isCurrentScope(scope)) return;
      const previous = favoriteIdsRef.current;
      toggleGenRef.current++;
      applyIds(toggleFavoriteId(previous, cardId));
      void post<CardFavoriteToggleResult>(
        `/learners/${learnerId}/favorites/toggle`,
        { cardId },
        undefined,
        scope,
      )
        .then((result) => {
          if (!isCurrentScope(scope)) return;
          // 以服务端权威状态收敛（并发或重复点击时不被本地乐观值带偏）。
          applyIds(withFavoriteState(favoriteIdsRef.current, result.cardId, result.favorited));
        })
        .catch((error) => {
          if (error instanceof StaleScopeError || !isCurrentScope(scope)) return;
          // 失败回滚到点击前集合并提示，不假成功。
          applyIds(previous);
          onErrorRef.current(error instanceof Error ? error.message : String(error));
        });
    },
    [learnerId, applyIds],
  );

  return {
    // 仅当集合确属当前档案时才对外可见，防止切换间隙串值。
    favoriteIds: loadedLearnerId === learnerId ? favoriteIds : EMPTY_IDS,
    toggleFavorite,
  };
}
