import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import {
  pageScrollLeft,
  scrollTargetForIndex,
  visibleCountForWidth,
  visibleRangeFromOffsets,
  type CarouselItemOffset,
  type CarouselRange,
} from "./carouselScrollModel";

/**
 * 原生横向滚动轮播（R09）：全部项都渲染，屏外项不 inert / 不 aria-hidden，
 * 键盘聚焦到屏外项时浏览器原生滚动会将其带入容器可见区（并在 focus 时
 * 仅滚动本容器补齐）。箭头按页 scrollBy 本容器，activeKey 变化用
 * scrollTo 本容器坐标定位，绝不调用 scrollIntoView 移动整页。
 * props 与家长端既有调用完全兼容（含 onNavigate、activeKey 语义）。
 */
export function LibraryCarousel<T>({
  items,
  itemKey,
  activeKey,
  label,
  renderItem,
  onNavigate,
  desktopVisible = 4,
  tabletVisible = 2,
  mobileVisible = 1,
}: {
  items: T[];
  itemKey: (item: T) => string;
  activeKey?: string;
  label: string;
  renderItem: (item: T) => ReactNode;
  onNavigate?: () => void;
  desktopVisible?: number;
  tabletVisible?: number;
  mobileVisible?: number;
}) {
  const viewport = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(desktopVisible);
  const [range, setRange] = useState<CarouselRange>({
    start: 0,
    end: 0,
    canPrev: false,
    canNext: false,
  });
  const rangeRef = useRef(range);
  const scrollRafRef = useRef<number | undefined>(undefined);
  const activeIndex = items.findIndex(item => itemKey(item) === activeKey);
  const hasItems = items.length > 0;
  const isOverflowing = range.canPrev || range.canNext || items.length > visible;

  // 量取各项相对容器内容左缘的 offset：left = 项左缘 - 容器左缘 + scrollLeft
  const measureOffsets = useCallback((el: HTMLDivElement): CarouselItemOffset[] => {
    const base = el.getBoundingClientRect().left;
    return [...el.querySelectorAll<HTMLElement>(".carousel-item")].map((node) => {
      const rect = node.getBoundingClientRect();
      return { left: rect.left - base + el.scrollLeft, width: rect.width };
    });
  }, []);

  const updateRange = useCallback(() => {
    const el = viewport.current;
    if (!el) return;
    const next = visibleRangeFromOffsets(
      measureOffsets(el),
      el.scrollLeft,
      el.clientWidth,
      el.scrollWidth,
    );
    const prev = rangeRef.current;
    if (
      prev.start !== next.start || prev.end !== next.end ||
      prev.canPrev !== next.canPrev || prev.canNext !== next.canNext
    ) {
      rangeRef.current = next;
      setRange(next);
    }
  }, [measureOffsets]);

  useEffect(() => () => {
    if (scrollRafRef.current !== undefined) window.cancelAnimationFrame(scrollRafRef.current);
  }, []);

  // 滚动事件用 rAF 节流聚合（一次滚动帧内只量一次）
  const scheduleRangeUpdate = useCallback(() => {
    if (scrollRafRef.current !== undefined) return;
    scrollRafRef.current = window.requestAnimationFrame(() => {
      scrollRafRef.current = undefined;
      updateRange();
    });
  }, [updateRange]);

  // 按容器宽度三档设置 --carousel-visible（阈值与旧实现一致），变化后重算范围
  useLayoutEffect(() => {
    const el = viewport.current;
    if (!el) return;
    const apply = (width: number) => {
      setVisible((prev) => {
        const next = visibleCountForWidth(width, desktopVisible, tabletVisible, mobileVisible);
        return prev === next ? prev : next;
      });
    };
    apply(el.clientWidth);
    const observer = new ResizeObserver(([entry]) => apply(entry.contentRect.width));
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasItems, desktopVisible, tabletVisible, mobileVisible]);

  // 列表变化/初挂载后先量一次范围（箭头 disabled 与位置文字据此）
  useLayoutEffect(() => {
    updateRange();
  }, [items, updateRange]);

  // activeKey 变化（及列表/可见数变化）时把选中项在容器内滚到可见
  useLayoutEffect(() => {
    const el = viewport.current;
    if (!el || activeIndex < 0) return;
    const target = scrollTargetForIndex(
      activeIndex,
      measureOffsets(el),
      el.scrollLeft,
      el.clientWidth,
      el.scrollWidth,
    );
    if (target !== null && target !== el.scrollLeft) {
      el.scrollTo({ left: target, behavior: "auto" });
    }
    updateRange();
    // items 数组引用变化即重跑，保证列表刷新后选中项仍可见；visible 变化（旋转/缩放）同样保持
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeIndex, activeKey, items, visible]);

  // 键盘 Tab 到屏外项时仅滚动本容器补齐可见（原生聚焦滚动之外双保险，不动整页）
  const handleFocus = (event: React.FocusEvent<HTMLDivElement>) => {
    const el = viewport.current;
    const target = event.target instanceof HTMLElement ? event.target : null;
    const itemNode = target?.closest<HTMLElement>(".carousel-item");
    if (!el || !itemNode) return;
    const children = [...el.querySelectorAll<HTMLElement>(".carousel-item")];
    const index = children.indexOf(itemNode);
    if (index < 0) return;
    const next = visibleRangeFromOffsets(
      measureOffsets(el),
      el.scrollLeft,
      el.clientWidth,
      el.scrollWidth,
    );
    if (index >= next.start && index <= next.end) return;
    const scrollTarget = scrollTargetForIndex(
      index,
      measureOffsets(el),
      el.scrollLeft,
      el.clientWidth,
      el.scrollWidth,
    );
    if (scrollTarget !== null && scrollTarget !== el.scrollLeft) {
      el.scrollTo({ left: scrollTarget, behavior: "auto" });
      scheduleRangeUpdate();
    }
  };

  const move = (direction: number) => {
    const el = viewport.current;
    if (!el) return;
    onNavigate?.();
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    const target = pageScrollLeft(el.scrollLeft, el.clientWidth, el.scrollWidth, direction);
    el.scrollBy({
      left: target - el.scrollLeft,
      behavior: reduced ? "auto" : "smooth",
    });
  };

  if (!items.length) return null;
  const unitWord = label === "卡片" ? "张卡片" : label === "单元" ? "个单元" : "个卡片库";
  return (
    <div className="library-carousel-block">
      <div className={`library-carousel${isOverflowing ? " is-overflowing" : ""}`} role="region" aria-label={`${label}列表`} aria-roledescription="轮播列表">
        <button type="button" className="carousel-arrow carousel-previous" aria-label={`上一组${label}`} title={`上一组${label}`} disabled={!range.canPrev} onClick={() => move(-1)}>
          <ChevronLeft size={23} aria-hidden="true" />
        </button>
        <div
          className="carousel-viewport"
          ref={viewport}
          onScroll={scheduleRangeUpdate}
          onFocus={handleFocus}
        >
          <div className="carousel-track" style={{ "--carousel-visible": visible } as CSSProperties}>
            {items.map((item) => (
              <div className="carousel-item" key={itemKey(item)}>{renderItem(item)}</div>
            ))}
          </div>
        </div>
        <button type="button" className="carousel-arrow carousel-next" aria-label={`下一组${label}`} title={`下一组${label}`} disabled={!range.canNext} onClick={() => move(1)}>
          <ChevronRight size={23} aria-hidden="true" />
        </button>
      </div>
      <p className="carousel-position" role="status">{range.start + 1}–{range.end + 1} / {items.length} {unitWord}</p>
    </div>
  );
}
