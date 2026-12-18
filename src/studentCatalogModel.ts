import type {
  CourseCoverageNode,
  CourseCoverageReport,
  CourseSection,
  SectionCoverageNode,
  UnitCoverageNode,
} from "./types";

/**
 * 学生只读教材视图模型（R09）：从既有教材目录响应与当前档案覆盖率报告
 * 中只投影学生需要的字段（名称、编号、排序、进度），搜索/排序/展开
 * 默认项全部在此纯计算。视图里没有任何编辑/归档/复制等管理动作，
 * 组件也只发 GET 请求（目录 + 按 learnerId 的覆盖率），不调用管理接口。
 * CollectionLike 用结构化可选字段：真实 Collection 的 archived 必填、
 * 其余可选，两者都满足此结构（测试夹具也可省略未用字段）。
 */
export type StudentCatalogCollectionLike = {
  id: string;
  name: string;
  unitCode?: string;
  sortOrder?: number;
  archived?: boolean;
  deleted?: boolean;
};

export type StudentCatalogSectionLike = Pick<
  CourseSection,
  "id" | "name" | "code" | "sortOrder"
> & { collections: readonly StudentCatalogCollectionLike[] };

export type StudentCatalogCourseLike = {
  id: string;
  name: string;
  publisher?: string;
  stage?: string;
  sortOrder?: number;
  sections: readonly StudentCatalogSectionLike[];
};

export type StudentCatalogResponseLike = {
  courses: readonly StudentCatalogCourseLike[];
  unassignedCollections: readonly StudentCatalogCollectionLike[];
};

export type StudentCatalogCoverageLike = Pick<
  CourseCoverageReport,
  "courses" | "unassigned"
>;

export type StudentUnitProgress = {
  practicedCards: number;
  totalCards: number;
  masteredCards: number;
  coveragePercent: number;
  masteryPercent: number;
  completed: boolean;
};

export type StudentCatalogUnitView = {
  id: string;
  name: string;
  unitCode?: string;
  sortOrder: number;
  progress?: StudentUnitProgress;
};

export type StudentCatalogSectionView = {
  id: string;
  name: string;
  code?: string;
  sortOrder: number;
  progress?: StudentUnitProgress;
  units: StudentCatalogUnitView[];
};

export type StudentCatalogCourseView = {
  id: string;
  name: string;
  subtitle?: string;
  sortOrder: number;
  progress?: StudentUnitProgress;
  sections: StudentCatalogSectionView[];
};

export type StudentCatalogView = {
  courses: StudentCatalogCourseView[];
  unassigned: StudentCatalogUnitView[];
};

type ProgressNode = Omit<UnitCoverageNode, "collectionId" | "name" | "sortOrder" | "unitCode" | "courseSectionId">;

function toProgress(node: ProgressNode | undefined): StudentUnitProgress | undefined {
  if (!node) return undefined;
  return {
    practicedCards: node.practicedCards,
    totalCards: node.totalCards,
    masteredCards: node.masteredCards,
    coveragePercent: node.coveragePercent,
    masteryPercent: node.masteryPercent,
    completed: node.completed,
  };
}

/** sortOrder 升序、原顺序兜底的稳定排序（Decorate-Sort-Undecorate）。 */
function bySortOrder<T>(items: readonly T[], orderOf: (item: T) => number | undefined): T[] {
  return items
    .map((item, index) => ({ item, index, order: orderOf(item) ?? 0 }))
    .sort((a, b) => a.order - b.order || a.index - b.index)
    .map(({ item }) => item);
}

function isStudentVisibleUnit(unit: StudentCatalogCollectionLike): boolean {
  return !unit.archived && !unit.deleted;
}

function unitView(
  unit: StudentCatalogCollectionLike,
  unitProgress: Map<string, UnitCoverageNode>,
): StudentCatalogUnitView {
  return {
    id: unit.id,
    name: unit.name,
    unitCode: unit.unitCode || undefined,
    sortOrder: unit.sortOrder ?? 0,
    progress: toProgress(unitProgress.get(unit.id)),
  };
}

function matchesQuery(unit: StudentCatalogCollectionLike, query: string): boolean {
  if (!query) return true;
  const needle = query.toLowerCase();
  return (
    unit.name.toLowerCase().includes(needle) ||
    (unit.unitCode ?? "").toLowerCase().includes(needle)
  );
}

export function buildStudentCatalogView(
  catalog: StudentCatalogResponseLike,
  query: string,
  coverage: StudentCatalogCoverageLike | undefined,
): StudentCatalogView {
  const needle = query.trim().toLowerCase();

  const courseProgress = new Map<string, CourseCoverageNode>();
  const sectionProgress = new Map<string, SectionCoverageNode>();
  const unitProgress = new Map<string, UnitCoverageNode>();
  for (const course of coverage?.courses ?? []) {
    courseProgress.set(course.courseId, course);
    for (const section of course.sections) {
      sectionProgress.set(section.sectionId, section);
      for (const unit of section.units) unitProgress.set(unit.collectionId, unit);
    }
  }
  for (const unit of coverage?.unassigned ?? []) unitProgress.set(unit.collectionId, unit);

  const courses: StudentCatalogCourseView[] = [];
  for (const course of bySortOrder(catalog.courses, (c) => c.sortOrder)) {
    const sections: StudentCatalogSectionView[] = [];
    for (const section of bySortOrder(course.sections, (s) => s.sortOrder)) {
      const units = bySortOrder(
        section.collections.filter(isStudentVisibleUnit).filter((u) => matchesQuery(u, needle)),
        (u) => u.sortOrder,
      ).map((unit) => unitView(unit, unitProgress));
      // 搜索时只保留有命中单元的册次；无查询时保留空册次供查看结构。
      if (needle && units.length === 0) continue;
      sections.push({
        id: section.id,
        name: section.name,
        code: section.code || undefined,
        sortOrder: section.sortOrder ?? 0,
        progress: toProgress(sectionProgress.get(section.id)),
        units,
      });
    }
    if (needle && sections.length === 0) continue;
    const subtitle = [course.publisher, course.stage].filter(Boolean).join(" · ");
    courses.push({
      id: course.id,
      name: course.name,
      subtitle: subtitle || undefined,
      sortOrder: course.sortOrder ?? 0,
      progress: toProgress(courseProgress.get(course.id)),
      sections,
    });
  }

  const unassigned = bySortOrder(
    catalog.unassignedCollections.filter(isStudentVisibleUnit).filter((u) => matchesQuery(u, needle)),
    (u) => u.sortOrder,
  ).map((unit) => unitView(unit, unitProgress));

  return { courses, unassigned };
}

/** 默认展开：排序后第一本有单元的册次；搜索视图下即首个命中册次。 */
export function defaultExpandedSectionId(view: StudentCatalogView): string | undefined {
  for (const course of view.courses) {
    for (const section of course.sections) {
      if (section.units.length > 0) return section.id;
    }
  }
  return undefined;
}
