import { useEffect, useMemo, useState } from "react";
import { Check, ChevronDown } from "lucide-react";
import { api, captureScope, isCurrentScope } from "./db";
import {
  buildCourseCatalogFromLocal,
  readLocalCatalogRows,
  shouldFallBackToLocalCatalog,
  shouldUseLocalCatalog,
  type CourseCatalogResponse,
} from "./courseCatalogLocal";
import { ModalDialog } from "./ModalDialog";
import {
  buildUnitScopeModel,
  resolveUnitScopeDisplayName,
  type UnitScopeOption,
} from "./unitScopePickerModel";
import type { Card, Collection } from "./types";
import "./unit-scope-picker.css";

/**
 * 共用单元选择器：触发钮显示当前范围（册 + 单元名），点击弹出「教材 → 册次 → 单元」
 * 分组弹框（结构与教材管理页同构，但只列名称与卡数）。选择结果经 onSelect 以既有
 * selected 语义（collectionId | "all" | "unassigned"）上报，练习/学习两页共用，
 * 其他页面需要选单元时也可直接复用本组件。目录数据本地优先、失败回退服务器，
 * 目录不可用时降级为卡片库平铺列表（仍可选）。
 */
export type UnitScopePublicOption = { id: string; name: string; cardCount?: number };

export function UnitScopePicker({
  collections,
  cards,
  selected,
  onSelect,
  title = "选择学习 / 练习范围",
  changeLabel = "换单元",
  prefixLabel,
  includeQuickScopes = true,
  currentLabel,
  publicOptions,
  publicSelectedId,
  onSelectPublic,
  publicHeading = "公共卡片库",
}: {
  collections: Collection[];
  cards: Card[];
  selected: string;
  onSelect: (id: string) => void;
  title?: string;
  changeLabel?: string;
  prefixLabel?: string;
  includeQuickScopes?: boolean;
  /** 触发钮显示名覆盖（如语音库选中了公共卡片库时显示其名称）；缺省按 selected 解析。 */
  currentLabel?: string;
  /** 弹框底部附加分组（公共卡片库）：语音库等需要跨作用域选择时传入。 */
  publicOptions?: UnitScopePublicOption[];
  publicSelectedId?: string;
  onSelectPublic?: (id: string) => void;
  publicHeading?: string;
}) {
  const [open, setOpen] = useState(false);
  const [catalog, setCatalog] = useState<CourseCatalogResponse | null>(null);

  // 目录树本地优先加载（与教材目录页同一口径）：本地结构完整直接组装，
  // 否则回源服务器，服务器失败但本地有部分行时用本地组装兜底。
  useEffect(() => {
    let active = true;
    const scope = captureScope();
    void (async () => {
      let rows: Awaited<ReturnType<typeof readLocalCatalogRows>> | undefined;
      try {
        rows = await readLocalCatalogRows(scope);
      } catch {
        return;
      }
      if (!active || !isCurrentScope(scope)) return;
      if (rows && shouldUseLocalCatalog(rows, false)) {
        setCatalog(buildCourseCatalogFromLocal(rows));
        return;
      }
      try {
        const server = await api<CourseCatalogResponse>("/course-catalog", {}, scope);
        if (active && isCurrentScope(scope)) setCatalog(server);
      } catch {
        if (active && isCurrentScope(scope) && rows && shouldFallBackToLocalCatalog(rows, false)) {
          setCatalog(buildCourseCatalogFromLocal(rows));
        }
      }
    })();
    return () => { active = false; };
  }, []);

  const cardCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const card of cards) {
      if (card.deleted || !card.collectionId) continue;
      counts.set(card.collectionId, (counts.get(card.collectionId) ?? 0) + 1);
    }
    return counts;
  }, [cards]);

  const totalCards = useMemo(
    () => cards.reduce((sum, card) => sum + (card.deleted ? 0 : 1), 0),
    [cards],
  );
  const unassignedCards = useMemo(() => {
    const activeIDs = new Set(
      collections.filter((c) => !c.archived && !c.deleted).map((c) => c.id),
    );
    return cards.reduce(
      (sum, card) =>
        sum + (!card.deleted && (!card.collectionId || !activeIDs.has(card.collectionId)) ? 1 : 0),
      0,
    );
  }, [cards, collections]);

  const model = useMemo(
    () => buildUnitScopeModel(catalog, collections, cardCounts),
    [catalog, collections, cardCounts],
  );
  const displayName = currentLabel ?? resolveUnitScopeDisplayName(selected, catalog, collections);

  const pick = (id: string) => {
    onSelect(id);
    setOpen(false);
  };

  const renderOption = (unit: UnitScopeOption) => {
    const isSelected = selected === unit.collectionId;
    return (
      <button
        type="button"
        key={unit.collectionId}
        className={`unit-scope-option${isSelected ? " is-selected" : ""}`}
        aria-pressed={isSelected}
        aria-label={`选择单元：${unit.displayName}`}
        onClick={() => pick(unit.collectionId)}
      >
        {unit.subLabel && <span className="unit-scope-option-code">{unit.subLabel}</span>}
        <span className="unit-scope-option-name">{unit.name}</span>
        {typeof unit.cardCount === "number" && (
          <span className="unit-scope-option-count">{unit.cardCount} 张卡</span>
        )}
        {isSelected && <Check className="unit-scope-option-check" size={15} aria-hidden="true" />}
      </button>
    );
  };

  return (
    <>
      <button
        type="button"
        className="unit-scope-trigger"
        aria-haspopup="dialog"
        aria-label={`当前范围：${displayName}，点击换单元`}
        onClick={() => setOpen(true)}
      >
        {prefixLabel && <span className="unit-scope-prefix">{prefixLabel}</span>}
        <span className="unit-scope-current">{displayName}</span>
        <span className="unit-scope-change">
          {changeLabel} <ChevronDown size={14} aria-hidden="true" />
        </span>
      </button>
      <ModalDialog open={open} title={title} wide onClose={() => setOpen(false)}>
        <div className="unit-scope-dialog">
          {includeQuickScopes && (
            <div className="unit-scope-quick" role="group" aria-label="快捷范围">
              <button
                type="button"
                className={`unit-scope-option${selected === "all" ? " is-selected" : ""}`}
                aria-pressed={selected === "all"}
                onClick={() => pick("all")}
              >
                <span className="unit-scope-option-name">全部卡片库</span>
                <span className="unit-scope-option-count">{totalCards} 张卡</span>
                {selected === "all" && <Check className="unit-scope-option-check" size={15} aria-hidden="true" />}
              </button>
              <button
                type="button"
                className={`unit-scope-option${selected === "unassigned" ? " is-selected" : ""}`}
                aria-pressed={selected === "unassigned"}
                onClick={() => pick("unassigned")}
              >
                <span className="unit-scope-option-name">未分组</span>
                <span className="unit-scope-option-count">{unassignedCards} 张卡</span>
                {selected === "unassigned" && <Check className="unit-scope-option-check" size={15} aria-hidden="true" />}
              </button>
            </div>
          )}
          {model.courses.map((course) => (
            <section className="unit-scope-course" key={course.courseId} aria-label={course.courseName}>
              <h3>{course.courseName}</h3>
              {course.sections.map((section) => (
                <div className="unit-scope-section" key={section.sectionId}>
                  <h4>
                    {section.sectionName}
                    {section.sectionCode && <span className="badge">{section.sectionCode}</span>}
                  </h4>
                  <div className="unit-scope-grid">{section.units.map(renderOption)}</div>
                </div>
              ))}
            </section>
          ))}
          {model.unassigned.length > 0 && (
            <section className="unit-scope-course" aria-label="未归类卡片库">
              <h3>未归类卡片库</h3>
              <div className="unit-scope-grid">{model.unassigned.map(renderOption)}</div>
            </section>
          )}
          {publicOptions && publicOptions.length > 0 && (
            <section className="unit-scope-course" aria-label={publicHeading}>
              <h3>{publicHeading}</h3>
              <div className="unit-scope-grid">
                {publicOptions.map((option) => {
                  const isSelected = publicSelectedId === option.id;
                  return (
                    <button
                      type="button"
                      key={option.id}
                      className={`unit-scope-option${isSelected ? " is-selected" : ""}`}
                      aria-pressed={isSelected}
                      aria-label={`选择公共卡片库：${option.name}`}
                      onClick={() => { onSelectPublic?.(option.id); setOpen(false); }}
                    >
                      <span className="unit-scope-option-name">{option.name}</span>
                      {typeof option.cardCount === "number" && (
                        <span className="unit-scope-option-count">{option.cardCount} 张卡</span>
                      )}
                      {isSelected && <Check className="unit-scope-option-check" size={15} aria-hidden="true" />}
                    </button>
                  );
                })}
              </div>
            </section>
          )}
          {model.courses.length === 0 && model.unassigned.length === 0 && (
            <p className="muted">还没有卡片库，可到卡片库创建，或到公共资料库添加。</p>
          )}
        </div>
      </ModalDialog>
    </>
  );
}
