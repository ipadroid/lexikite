import { describe, expect, it } from "vitest";
import {
  pageScrollLeft,
  scrollTargetForIndex,
  visibleCountForWidth,
  visibleRangeFromOffsets,
  type CarouselItemOffset,
} from "./carouselScrollModel";

// 5 项、每项 100 宽、间距已含在 offset 中：left = 0/116/232/348/464，总宽 564
const offsets: CarouselItemOffset[] = [0, 116, 232, 348, 464].map((left) => ({ left, width: 100 }));
const VIEW = 332; // 恰好露出第 0、1 项与第 2 项左边缘的一段
const TOTAL = 564;

describe("visibleCountForWidth 旧三档宽度阈值保持不变", () => {
  it.each([
    [1200, 6, 3, 2, 6],
    [720, 6, 3, 2, 6],
    [719, 6, 3, 2, 3],
    [440, 6, 3, 2, 3],
    [439, 6, 3, 2, 2],
    [320, 4, 2, 1, 1],
  ])("width=%i desktop=%i tablet=%i mobile=%i → %i", (w, d, t, m, expected) => {
    expect(visibleCountForWidth(w, d, t, m)).toBe(expected);
  });
});

describe("visibleRangeFromOffsets", () => {
  it("初始位置：首项可见、不可左翻、可右翻", () => {
    expect(visibleRangeFromOffsets(offsets, 0, VIEW, TOTAL)).toEqual({
      start: 0,
      end: 2,
      canPrev: false,
      canNext: true,
    });
  });

  it("滚到末尾：末项可见、不可右翻", () => {
    const max = TOTAL - VIEW; // 232，视口 232..564：第 1 项已完全移出画面
    expect(visibleRangeFromOffsets(offsets, max, VIEW, TOTAL)).toEqual({
      start: 2,
      end: 4,
      canPrev: true,
      canNext: false,
    });
  });

  it("全部装得下时两向都不可翻", () => {
    expect(visibleRangeFromOffsets(offsets, 0, TOTAL, TOTAL)).toEqual({
      start: 0,
      end: 4,
      canPrev: false,
      canNext: false,
    });
  });

  it("空列表安全回退到第 0 项且不可翻", () => {
    expect(visibleRangeFromOffsets([], 0, VIEW, 0)).toEqual({
      start: 0,
      end: 0,
      canPrev: false,
      canNext: false,
    });
  });

  it("1px 级别的残余滚动不误报可翻（canPrev/canNext 留边）", () => {
    expect(visibleRangeFromOffsets(offsets, 1, VIEW, TOTAL).canPrev).toBe(false);
    expect(visibleRangeFromOffsets(offsets, TOTAL - VIEW - 1, VIEW, TOTAL).canNext).toBe(false);
  });
});

describe("pageScrollLeft 箭头按页滚动并夹取到容器范围", () => {
  it.each([
    [0, 1, TOTAL - VIEW], // 一页宽 332 超过最大滚动 232，夹取到末尾
    [0, -1, 0],
    [TOTAL - VIEW, 1, TOTAL - VIEW],
    [100, -1, 0],
  ])("scrollLeft=%i dir=%i → %i", (left, dir, expected) => {
    expect(pageScrollLeft(left, VIEW, TOTAL, dir)).toBe(expected);
  });

  it("向右一页约进一个视口宽（不逐项磨）", () => {
    expect(pageScrollLeft(0, VIEW, 2000, 1)).toBe(VIEW);
    expect(pageScrollLeft(VIEW, VIEW, 2000, -1)).toBe(0);
  });
});

describe("scrollTargetForIndex 选中项在容器内滚到可见（最小滚动）", () => {
  it("已完全可见的项不滚动", () => {
    expect(scrollTargetForIndex(1, offsets, 0, VIEW, TOTAL)).toBe(0);
    expect(scrollTargetForIndex(0, offsets, 0, VIEW, TOTAL)).toBe(0);
  });

  it("右侧屏外项：滚到其右边缘贴齐容器右缘", () => {
    // 第 4 项 right=564 → 564-332=232
    expect(scrollTargetForIndex(4, offsets, 0, VIEW, TOTAL)).toBe(232);
  });

  it("左侧屏外项：滚到其左边缘贴齐容器左缘", () => {
    expect(scrollTargetForIndex(0, offsets, 232, VIEW, TOTAL)).toBe(0);
    expect(scrollTargetForIndex(1, offsets, 232, VIEW, TOTAL)).toBe(116);
  });

  it("部分露出但不完整时补滚到完整可见", () => {
    // 第 2 项 232..332 在 VIEW=332 时正好完整；收窄到 300 后右边缘 332 超出 → 32
    expect(scrollTargetForIndex(2, offsets, 0, 300, TOTAL)).toBe(32);
  });

  it("越界索引返回 null（调用方不滚动）", () => {
    expect(scrollTargetForIndex(-1, offsets, 0, VIEW, TOTAL)).toBeNull();
    expect(scrollTargetForIndex(5, offsets, 0, VIEW, TOTAL)).toBeNull();
    expect(scrollTargetForIndex(0, [], 0, VIEW, 0)).toBeNull();
  });

  it("目标始终夹取在 [0, scrollWidth-clientWidth] 内，不会整页跳", () => {
    for (let i = 0; i < offsets.length; i++) {
      const target = scrollTargetForIndex(i, offsets, 100, VIEW, TOTAL);
      expect(target).not.toBeNull();
      expect(target!).toBeGreaterThanOrEqual(0);
      expect(target!).toBeLessThanOrEqual(TOTAL - VIEW);
    }
  });
});
