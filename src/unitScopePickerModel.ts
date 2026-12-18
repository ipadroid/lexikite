import type { CourseCatalogResponse } from "./courseCatalogLocal";
import type { Collection } from "./types";

/**
 * 共用单元选择器纯模型（练习页 / 学习页共用）：
 * 按「教材 → 册次 → 单元」分组，单元显示名为「册 + 单元」（册代码优先，缺失时用册名）。
 * 只做展示口径转换，不改变既有 selected 语义（collectionId | "all" | "unassigned"）。
 */
export type UnitScopeOption = {
  collectionId: string;
  name: string;
  /** 弹框卡片小字：册代码 · 单元编号（缺项省略）。 */
  subLabel: string;
  /** 当前范围条显示名：册代码（或册名）· 单元名；未归类仅单元名。 */
  displayName: string;
  cardCount?: number;
};

export type UnitScopeSectionGroup = {
  sectionId: string;
  sectionName: string;
  sectionCode?: string;
  units: UnitScopeOption[];
};

export type UnitScopeCourseGroup = {
  courseId: string;
  courseName: string;
  sections: UnitScopeSectionGroup[];
};

export type UnitScopeModel = {
  courses: UnitScopeCourseGroup[];
  /** 未归类（未挂任何册次）的卡片库，连同目录不可用时的全部卡片库。 */
  unassigned: UnitScopeOption[];
};

function isSelectable(collection: Collection): boolean {
  return !collection.deleted && !collection.archived;
}

/** 册标签：册代码优先，缺失时用册名。 */
export function sectionScopeLabel(sectionName: string, sectionCode?: string): string {
  return sectionCode?.trim() || sectionName;
}

/** 单元在弹框卡片上的小字：册代码 · 单元编号。 */
export function unitScopeSubLabel(
  sectionCode: string | undefined,
  unitCode: string | undefined,
): string {
  return [sectionCode?.trim(), unitCode?.trim()].filter(Boolean).join(" · ");
}

/** 单元显示名：册代码（或册名）· 单元名；无册时仅单元名。 */
export function unitScopeDisplayName(
  collectionName: string,
  sectionLabel?: string,
): string {
  const label = sectionLabel?.trim();
  return label ? `${label} · ${collectionName}` : collectionName;
}

function toOption(
  collection: Collection,
  sectionLabel: string | undefined,
  sectionCode: string | undefined,
  cardCounts?: ReadonlyMap<string, number>,
): UnitScopeOption {
  return {
    collectionId: collection.id,
    name: collection.name,
    subLabel: unitScopeSubLabel(sectionCode, collection.unitCode),
    displayName: unitScopeDisplayName(collection.name, sectionLabel),
    cardCount: cardCounts?.get(collection.id),
  };
}

/**
 * 组装选择器模型：
 * - 目录可用：按目录树（教材→册→单元，顺序即目录顺序）分组，归档/已删卡片库不列；
 * - 未归类桶 = 目录未归类 + 本地卡片库中未出现在任何册次者（去重，保证每个可选卡片库恰出现一次）；
 * - 目录不可用（null）：全部可选卡片库进未归类桶，仍可正常选择（离线/未同步降级）。
 */
export function buildUnitScopeModel(
  catalog: CourseCatalogResponse | null,
  collections: readonly Collection[],
  cardCounts?: ReadonlyMap<string, number>,
): UnitScopeModel {
  const selectable = collections.filter(isSelectable);
  const seen = new Set<string>();

  const courses: UnitScopeCourseGroup[] = [];
  if (catalog) {
    for (const course of catalog.courses) {
      if (course.deleted) continue;
      const sections: UnitScopeSectionGroup[] = [];
      for (const section of course.sections) {
        if (section.deleted) continue;
        const label = sectionScopeLabel(section.name, section.code);
        const units = section.collections
          .filter(isSelectable)
          .map((collection) => {
            seen.add(collection.id);
            return toOption(collection, label, section.code, cardCounts);
          });
        if (units.length) {
          sections.push({
            sectionId: section.id,
            sectionName: section.name,
            sectionCode: section.code?.trim() || undefined,
            units,
          });
        }
      }
      if (sections.length) {
        courses.push({ courseId: course.id, courseName: course.name, sections });
      }
    }
  }

  const unassigned: UnitScopeOption[] = [];
  const pushUnassigned = (collection: Collection) => {
    if (!isSelectable(collection) || seen.has(collection.id)) return;
    seen.add(collection.id);
    unassigned.push(toOption(collection, undefined, undefined, cardCounts));
  };
  for (const collection of catalog?.unassignedCollections ?? []) pushUnassigned(collection);
  for (const collection of selectable) pushUnassigned(collection);

  return { courses, unassigned };
}

/** 当前范围条文案：快捷范围用固定文案，具体单元优先目录显示名，目录缺失时回退卡片库名。 */
export function resolveUnitScopeDisplayName(
  selected: string,
  catalog: CourseCatalogResponse | null,
  collections: readonly Collection[],
): string {
  if (selected === "all") return "全部卡片库";
  if (selected === "unassigned") return "未分组";
  if (catalog) {
    for (const course of catalog.courses) {
      for (const section of course.sections) {
        const unit = section.collections.find((item) => item.id === selected);
        if (unit) {
          return unitScopeDisplayName(
            unit.name,
            sectionScopeLabel(section.name, section.code),
          );
        }
      }
    }
  }
  return collections.find((item) => item.id === selected)?.name || "卡片库";
}
