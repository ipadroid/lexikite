/**
 * LibraryCarousel 原生横向滚动的纯计算（R09）。
 * 组件只负责量 DOM（每项相对容器内容左缘的 offset 与宽、容器
 * scrollLeft/clientWidth/scrollWidth），范围/箭头/选中项定位全部在此计算，
 * 便于表驱动测试；不涉及任何页面级滚动。
 */
export type CarouselItemOffset = { left: number; width: number };

export type CarouselRange = {
  start: number;
  end: number;
  canPrev: boolean;
  canNext: boolean;
};

/** 形容旧实现的三档已用阈值（≥720 桌面 / ≥440 平板 / 其余手机），保持不变。 */
export function visibleCountForWidth(
  width: number,
  desktopVisible: number,
  tabletVisible: number,
  mobileVisible: number,
): number {
  return width >= 720 ? desktopVisible : width >= 440 ? tabletVisible : mobileVisible;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function maxScrollLeft(clientWidth: number, scrollWidth: number): number {
  return Math.max(0, scrollWidth - clientWidth);
}

/**
 * 由各项 offset 与容器当前 scrollLeft 求可见范围与箭头可用态。
 * 边缘留 2px 容差，避免亚像素残余滚动误报可翻方向。
 */
export function visibleRangeFromOffsets(
  offsets: readonly CarouselItemOffset[],
  scrollLeft: number,
  clientWidth: number,
  scrollWidth: number,
): CarouselRange {
  const viewLeft = scrollLeft;
  const viewRight = scrollLeft + clientWidth;
  const visibleIndexes = offsets
    .map((item, index) => ({ index, left: item.left, right: item.left + item.width }))
    .filter(({ left, right }) => right > viewLeft + 1 && left < viewRight - 1)
    .map(({ index }) => index);
  return {
    start: visibleIndexes[0] ?? 0,
    end: visibleIndexes[visibleIndexes.length - 1] ?? 0,
    canPrev: scrollLeft > 2,
    canNext: scrollLeft + clientWidth < scrollWidth - 2,
  };
}

/** 箭头按页滚动的目标 scrollLeft：步进一个视口宽并夹取到容器范围。 */
export function pageScrollLeft(
  scrollLeft: number,
  clientWidth: number,
  scrollWidth: number,
  direction: number,
): number {
  return clamp(scrollLeft + direction * clientWidth, 0, maxScrollLeft(clientWidth, scrollWidth));
}

/**
 * 选中项在容器内可见所需的最小滚动目标：已完整可见则不滚动；
 * 左侧屏外贴齐左缘、右侧屏外贴齐右缘；结果夹取在容器滚动范围内。
 * 越界索引返回 null。
 */
export function scrollTargetForIndex(
  index: number,
  offsets: readonly CarouselItemOffset[],
  scrollLeft: number,
  clientWidth: number,
  scrollWidth: number,
): number | null {
  const item = offsets[index];
  if (!item) return null;
  const max = maxScrollLeft(clientWidth, scrollWidth);
  const left = item.left;
  const right = item.left + item.width;
  if (left >= scrollLeft && right <= scrollLeft + clientWidth) return clamp(scrollLeft, 0, max);
  if (left < scrollLeft) return clamp(left, 0, max);
  return clamp(right - clientWidth, 0, max);
}
