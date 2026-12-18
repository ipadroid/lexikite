import { all, StaleScopeError, type DataScope } from "./db";
import type { Collection, Course, CourseSection } from "./types";

/**
 * 课程目录本地组装（小尾巴三）：把本地三仓行组装成与服务端
 * GET /api/course-catalog 完全同构的目录树（courses → sections → collections
 * + unassignedCollections）。组装口径逐项对齐服务端 course_catalog.go：
 * - 只过滤 deleted（教材/册次/卡片库）；archived 不过滤（覆盖率接口滤归档，
 *   但目录接口不滤，学生视图再在 studentCatalogModel 里滤归档单元）；
 * - 册次须所属教材有效（未删）才挂到教材下，孤儿册次丢弃；
 * - 卡片库挂册次以 courseSectionId 指向有效册次为准，否则进未归类桶
 *   （含指向已删/不存在册次、已删教材下册次）；
 * - 排序：教材 sortOrder→name→id；册次 sortOrder→name→id（同教材内）；
 *   卡片库 sortOrder→unitCode→name→id。
 * 同步侧 op=delete 已把已删课程/册次/卡片库从本地仓移除（见 db.ts
 * applySyncChangesPage），这里的 deleted 过滤是对本地 pending 卡片库等
 * 残留行（如本地软删未同步）的防御性对齐。
 */
export type CourseCatalogSectionNode = CourseSection & {
  collections: Collection[];
};

export type CourseCatalogCourseNode = Course & {
  sections: CourseCatalogSectionNode[];
};

export type CourseCatalogResponse = {
  courses: CourseCatalogCourseNode[];
  unassignedCollections: Collection[];
};

export type LocalCatalogRows = {
  courses: readonly Course[];
  sections: readonly CourseSection[];
  collections: readonly Collection[];
};

function compareText(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

// 与服务端 sort.Slice 的三级比较一致；sortOrder 缺失按 0。
function byCourseOrder(a: Course, b: Course): number {
  return (
    (a.sortOrder ?? 0) - (b.sortOrder ?? 0) ||
    compareText(a.name, b.name) ||
    compareText(a.id, b.id)
  );
}

function bySectionOrder(a: CourseSection, b: CourseSection): number {
  return (
    compareText(a.courseId, b.courseId) ||
    a.sortOrder - b.sortOrder ||
    compareText(a.name, b.name) ||
    compareText(a.id, b.id)
  );
}

function byCollectionOrder(a: Collection, b: Collection): number {
  return (
    (a.sortOrder ?? 0) - (b.sortOrder ?? 0) ||
    compareText(a.unitCode ?? "", b.unitCode ?? "") ||
    compareText(a.name, b.name) ||
    compareText(a.id, b.id)
  );
}

/** 本地行 → 目录树（纯函数，不修改入参）。 */
export function buildCourseCatalogFromLocal(rows: LocalCatalogRows): CourseCatalogResponse {
  const activeCourses = rows.courses.filter((c) => !c.deleted);
  const activeCourseIDs = new Set(activeCourses.map((c) => c.id));

  const activeSections = rows.sections
    .filter((s) => !s.deleted && activeCourseIDs.has(s.courseId))
    .slice()
    .sort(bySectionOrder);
  const activeSectionIDs = new Set(activeSections.map((s) => s.id));

  const collectionsBySection = new Map<string, Collection[]>();
  const unassignedCollections: Collection[] = [];
  for (const col of rows.collections) {
    if (col.deleted) continue;
    if (col.courseSectionId && activeSectionIDs.has(col.courseSectionId)) {
      const list = collectionsBySection.get(col.courseSectionId);
      if (list) list.push(col);
      else collectionsBySection.set(col.courseSectionId, [col]);
    } else {
      unassignedCollections.push(col);
    }
  }
  for (const list of collectionsBySection.values()) list.sort(byCollectionOrder);
  unassignedCollections.sort(byCollectionOrder);

  const sectionsByCourse = new Map<string, CourseCatalogSectionNode[]>();
  for (const section of activeSections) {
    const node: CourseCatalogSectionNode = {
      ...section,
      collections: collectionsBySection.get(section.id) ?? [],
    };
    const list = sectionsByCourse.get(section.courseId);
    if (list) list.push(node);
    else sectionsByCourse.set(section.courseId, [node]);
  }

  const courses = activeCourses
    .slice()
    .sort(byCourseOrder)
    .map((course) => ({ ...course, sections: sectionsByCourse.get(course.id) ?? [] }));

  return { courses, unassignedCollections };
}

/**
 * 本地充足性三档：
 * - structure：有效教材与册次行俱在，可信地本地组装（卡片库随同步落盘）；
 * - partial：只有教材行而无册次行（或无教材但有册次/卡片库）——结构不完整
 *   （同步可能先到教材行、册次/挂接未到，实测曾出现本地只有教材行而整本教材
 *   在本地目录中不可见），不直接信任本地，先读服务器，失败再回退本地部分；
 * - empty：三仓无有效行。
 */
export type LocalCatalogSufficiency = "structure" | "partial" | "empty";

function hasActive<T extends { deleted?: boolean }>(items: readonly T[]): boolean {
  return items.some((item) => !item.deleted);
}

export function assessLocalCatalog(rows: LocalCatalogRows): LocalCatalogSufficiency {
  if (hasActive(rows.courses) && hasActive(rows.sections)) return "structure";
  if (hasActive(rows.courses) || hasActive(rows.sections) || hasActive(rows.collections)) return "partial";
  return "empty";
}

/**
 * 是否直接用本地组装：非 preferServer 且本地有完整教材结构才用。
 * preferServer 为写后刷新/显式刷新路径——写刚在服务器成功，本地副本
 * 可能尚未合成（同步滞后），恒回源读一次，不在此用本地。
 */
export function shouldUseLocalCatalog(
  rows: LocalCatalogRows,
  preferServer = false,
): boolean {
  if (preferServer) return false;
  return assessLocalCatalog(rows) === "structure";
}

/**
 * 服务器读失败时是否回退本地组装：被动打开（非 preferServer）且本地
 * 至少有部分有效行时展示本地目录（离线打开）；preferServer 路径
 * （写后/显式刷新）失败不回退陈旧本地，由调用方报告错误并保留旧目录。
 */
export function shouldFallBackToLocalCatalog(
  rows: LocalCatalogRows,
  preferServer = false,
): boolean {
  if (preferServer) return false;
  return assessLocalCatalog(rows) !== "empty";
}

/**
 * 读取本地三仓（courses/courseSections/collections）。作用域沿用
 * db.all 的 scope 语义：scope 已切换时抛 StaleScopeError，IDB 读取
 * 失败抛原始错误——调用方据此区分“已切换、丢弃”与“本地坏了、回退服务器”。
 */
export async function readLocalCatalogRows(
  scope: DataScope,
): Promise<LocalCatalogRows> {
  const [courses, sections, collections] = await Promise.all([
    all<Course>("courses", scope),
    all<CourseSection>("courseSections", scope),
    all<Collection>("collections", scope),
  ]);
  return { courses, sections, collections };
}

export { StaleScopeError };
