import { describe, expect, it } from "vitest";
import type { Collection, Course, CourseSection } from "./types";
import {
  assessLocalCatalog,
  buildCourseCatalogFromLocal,
  shouldFallBackToLocalCatalog,
  shouldUseLocalCatalog,
  type LocalCatalogRows,
} from "./courseCatalogLocal";

// 夹具构造函数：必填字段给默认值，测试只写关心的差异字段。
function course(partial: Partial<Course> & { id: string }): Course {
  return { name: partial.id, ...partial };
}
function section(partial: Partial<CourseSection> & { id: string; courseId: string }): CourseSection {
  return { name: partial.id, sortOrder: 0, ...partial };
}
function collection(partial: Partial<Collection> & { id: string }): Collection {
  return { name: partial.id, description: "", archived: false, ...partial };
}
function rows(partial: Partial<LocalCatalogRows> = {}): LocalCatalogRows {
  return { courses: [], sections: [], collections: [], ...partial };
}

describe("buildCourseCatalogFromLocal 排序（对齐服务端 /course-catalog 口径）", () => {
  it("教材按 sortOrder、name、id 升序；册次按 sortOrder、name、id 升序", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [
        course({ id: "c-b", name: "同名", sortOrder: 1 }),
        course({ id: "c-a", name: "同名", sortOrder: 1 }),
        course({ id: "c-c", name: "ZZZ", sortOrder: 1 }),
        course({ id: "c-first", name: "最后", sortOrder: 0 }),
      ],
      sections: [
        section({ id: "s-b", courseId: "c-first", name: "同名册", sortOrder: 2 }),
        section({ id: "s-a", courseId: "c-first", name: "同名册", sortOrder: 2 }),
        section({ id: "s-0", courseId: "c-first", name: "序一", sortOrder: 1 }),
        section({ id: "s-other", courseId: "c-a", name: "他册", sortOrder: 0 }),
      ],
    }));
    expect(catalog.courses.map((c) => c.id)).toEqual(["c-first", "c-c", "c-a", "c-b"]);
    expect(catalog.courses[0].sections.map((s) => s.id)).toEqual(["s-0", "s-a", "s-b"]);
    expect(catalog.courses.find((c) => c.id === "c-a")?.sections.map((s) => s.id)).toEqual(["s-other"]);
  });

  it("单元按 sortOrder、unitCode、name、id 升序（unitCode 在 name 之前）", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [course({ id: "c1" })],
      sections: [section({ id: "s1", courseId: "c1" })],
      collections: [
        collection({ id: "u-name-a", name: "A 名", unitCode: "U2", sortOrder: 1, courseSectionId: "s1" }),
        collection({ id: "u-code-a", name: "Z 名", unitCode: "U1", sortOrder: 1, courseSectionId: "s1" }),
        collection({ id: "u-first", name: "序 0", unitCode: "U9", sortOrder: 0, courseSectionId: "s1" }),
        collection({ id: "u-same-b", name: "同名", unitCode: "U1", sortOrder: 1, courseSectionId: "s1" }),
      ],
    }));
    expect(catalog.courses[0].sections[0].collections.map((u) => u.id)).toEqual([
      "u-first",
      "u-code-a",
      "u-same-b",
      "u-name-a",
    ]);
  });
});

describe("buildCourseCatalogFromLocal 过滤（对齐服务端 catalog：只滤 deleted，不滤 archived）", () => {
  it("已删教材/册次/卡片库不展示；归档的不滤（与覆盖率口径不同，目录页照服务端展示）", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [
        course({ id: "c-live" }),
        course({ id: "c-del", deleted: true }),
        course({ id: "c-arch", archived: true }),
      ],
      sections: [
        section({ id: "s-live", courseId: "c-live" }),
        section({ id: "s-del", courseId: "c-live", deleted: true }),
        section({ id: "s-of-del", courseId: "c-del" }),
        section({ id: "s-arch", courseId: "c-live", archived: true }),
      ],
      collections: [
        collection({ id: "u-live", name: "A-live", courseSectionId: "s-live" }),
        collection({ id: "u-del", courseSectionId: "s-live", deleted: true }),
        collection({ id: "u-arch", name: "Z-arch", courseSectionId: "s-live", archived: true }),
      ],
    }));
    // 名称同为缺省 id 构造值，按 name 升序 c-arch 在 c-live 前；归档教材仍在列即口径要点
    expect(catalog.courses.map((c) => c.id)).toEqual(["c-arch", "c-live"]);
    const live = catalog.courses.find((c) => c.id === "c-live")!;
    expect(live.sections.map((s) => s.id)).toEqual(["s-arch", "s-live"]);
    expect(live.sections[1].collections.map((u) => u.id)).toEqual(["u-live", "u-arch"]);
    expect(catalog.unassignedCollections).toEqual([]);
  });

  it("同步已删行通常不在仓内（op=delete 直接移除），仓内残留 deleted 行同样被滤除", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [course({ id: "c1" })],
      collections: [collection({ id: "u-gone", deleted: true }), collection({ id: "u-stay" })],
    }));
    expect(catalog.unassignedCollections.map((u) => u.id)).toEqual(["u-stay"]);
  });
});

describe("buildCourseCatalogFromLocal 未归类桶", () => {
  it("无册次指向、指向已删/不存在册次、指向已删教材下册次的卡片库全部进未归类", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [course({ id: "c1" }), course({ id: "c-del", deleted: true })],
      sections: [
        section({ id: "s1", courseId: "c1" }),
        section({ id: "s-del", courseId: "c1", deleted: true }),
        section({ id: "s-of-del", courseId: "c-del" }),
      ],
      collections: [
        collection({ id: "u-in", courseSectionId: "s1" }),
        collection({ id: "u-none" }),
        collection({ id: "u-del-sec", courseSectionId: "s-del" }),
        collection({ id: "u-missing-sec", courseSectionId: "s-不存在" }),
        collection({ id: "u-of-del-course", courseSectionId: "s-of-del" }),
      ],
    }));
    expect(catalog.courses[0].sections[0].collections.map((u) => u.id)).toEqual(["u-in"]);
    expect(catalog.courses[0].sections.map((s) => s.id)).toEqual(["s1"]);
    // 未归类内部同口径排序：sortOrder 同为 0 时按 unitCode（空）、name（以 id 兜底构造）、id
    expect(catalog.unassignedCollections.map((u) => u.id).sort()).toEqual([
      "u-del-sec",
      "u-missing-sec",
      "u-none",
      "u-of-del-course",
    ]);
  });

  it("孤儿册次（所属教材不存在）不生成教材节点，其卡片库进未归类", () => {
    const catalog = buildCourseCatalogFromLocal(rows({
      sections: [section({ id: "s-orphan", courseId: "c-不存在" })],
      collections: [collection({ id: "u1", courseSectionId: "s-orphan" })],
    }));
    expect(catalog.courses).toEqual([]);
    expect(catalog.unassignedCollections.map((u) => u.id)).toEqual(["u1"]);
  });
});

describe("buildCourseCatalogFromLocal 空结构与不变性", () => {
  it("空课程 sections 为 []、空册次 collections 为 []、三仓皆空得到空目录", () => {
    expect(buildCourseCatalogFromLocal(rows())).toEqual({ courses: [], unassignedCollections: [] });
    const catalog = buildCourseCatalogFromLocal(rows({
      courses: [course({ id: "c1" })],
      sections: [section({ id: "s1", courseId: "c1" })],
    }));
    expect(catalog.courses[0].sections[0].collections).toEqual([]);
    const noSection = buildCourseCatalogFromLocal(rows({ courses: [course({ id: "c1" })] }));
    expect(noSection.courses[0].sections).toEqual([]);
  });

  it("不修改入参数组顺序，节点保留原始字段（含 sourceId/published 等）", () => {
    const inputCourses = [course({ id: "c2", sortOrder: 2 }), course({ id: "c1", sortOrder: 1, sourceId: "pub-1" })];
    const catalog = buildCourseCatalogFromLocal(rows({ courses: inputCourses }));
    expect(inputCourses.map((c) => c.id)).toEqual(["c2", "c1"]);
    expect(catalog.courses.map((c) => c.id)).toEqual(["c1", "c2"]);
    expect(catalog.courses[0].sourceId).toBe("pub-1");
  });
});

describe("本地充足性判定（回退判据表）", () => {
  const cases: Array<{
    name: string;
    input: LocalCatalogRows;
    assess: string;
    useLocal: boolean;
    fallbackLocal: boolean;
  }> = [
    {
      name: "三仓皆空 → 服务器",
      input: rows(),
      assess: "empty",
      useLocal: false,
      fallbackLocal: false,
    },
    {
      name: "仅卡片库有数据（无教材结构）→ 先服务器，服务器失败才本地组装未归类",
      input: rows({ collections: [collection({ id: "u1" })] }),
      assess: "partial",
      useLocal: false,
      fallbackLocal: true,
    },
    {
      name: "有孤儿册次但无教材（结构不完整）→ 同上（部分数据不可信）",
      input: rows({ sections: [section({ id: "s1", courseId: "c-x" })] }),
      assess: "partial",
      useLocal: false,
      fallbackLocal: true,
    },
    {
      name: "仅有有效教材但无册次（同步未完整）→ partial，回源服务器（防整本教材在本地不可见）",
      input: rows({ courses: [course({ id: "c1" })] }),
      assess: "partial",
      useLocal: false,
      fallbackLocal: true,
    },
    {
      name: "有效教材 + 册次 + 卡片库 → 本地优先",
      input: rows({
        courses: [course({ id: "c1" })],
        sections: [section({ id: "s1", courseId: "c1" })],
        collections: [collection({ id: "u1", courseSectionId: "s1" })],
      }),
      assess: "structure",
      useLocal: true,
      fallbackLocal: true,
    },
    {
      name: "教材全为已删残留行 → 按有效行计为空",
      input: rows({ courses: [course({ id: "c1", deleted: true })] }),
      assess: "empty",
      useLocal: false,
      fallbackLocal: false,
    },
    {
      name: "教材已删但卡片库有效 → partial（服务器失败时仍可展示未归类）",
      input: rows({
        courses: [course({ id: "c1", deleted: true })],
        collections: [collection({ id: "u1" })],
      }),
      assess: "partial",
      useLocal: false,
      fallbackLocal: true,
    },
  ];

  for (const tc of cases) {
    it(tc.name, () => {
      expect(assessLocalCatalog(tc.input)).toBe(tc.assess);
      expect(shouldUseLocalCatalog(tc.input)).toBe(tc.useLocal);
      expect(shouldUseLocalCatalog(tc.input, false)).toBe(tc.useLocal);
      expect(shouldFallBackToLocalCatalog(tc.input)).toBe(tc.fallbackLocal);
    });
  }

  it("preferServer（写后/显式刷新）恒不走本地：不直接用本地、服务器失败也不回退陈旧本地", () => {
    const input = rows({
      courses: [course({ id: "c1" })],
      collections: [collection({ id: "u1" })],
    });
    expect(shouldUseLocalCatalog(input, true)).toBe(false);
    expect(shouldFallBackToLocalCatalog(input, true)).toBe(false);
  });
});
