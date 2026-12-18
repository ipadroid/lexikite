import { describe, expect, it } from "vitest";
import {
  buildStudentCatalogView,
  defaultExpandedSectionId,
  type StudentCatalogCoverageLike,
  type StudentCatalogResponseLike,
} from "./studentCatalogModel";

const catalog: StudentCatalogResponseLike = {
  courses: [
    {
      id: "course-2",
      name: "新教材",
      sortOrder: 2,
      sections: [
        {
          id: "sec-b",
          name: "二册",
          sortOrder: 2,
          collections: [
            { id: "u3", name: "Unit 3 Animals", unitCode: "U3", sortOrder: 3 },
            { id: "u4", name: "Unit 4 Food", unitCode: "U4", sortOrder: 1 },
          ],
        },
        { id: "sec-empty", name: "空册次", sortOrder: 1, collections: [] },
      ],
    },
    {
      id: "course-1",
      name: "旧教材",
      publisher: "人教",
      sortOrder: 1,
      sections: [
        {
          id: "sec-a",
          name: "一册",
          sortOrder: 1,
          collections: [
            { id: "u2", name: "Unit 2 数字", sortOrder: 2 },
            { id: "u1", name: "Unit 1 问候", sortOrder: 1 },
            { id: "u-archived", name: "Archived Unit", sortOrder: 0, archived: true },
            { id: "u-deleted", name: "Deleted Unit", sortOrder: 0, deleted: true },
          ],
        },
      ],
    },
  ],
  unassignedCollections: [
    { id: "u-free", name: "Free Unit 自由单元", sortOrder: 0 },
    { id: "u-free2", name: "Another 自由", sortOrder: 1 },
  ],
};

const coverage: StudentCatalogCoverageLike = {
  unassigned: [
    { collectionId: "u1", name: "Unit 1 问候", sortOrder: 1, practicedCards: 3, totalCards: 10, masteredCards: 1, coveragePercent: 30, masteryPercent: 10, completed: false },
  ],
  courses: [
    {
      courseId: "course-1",
      name: "旧教材",
      sortOrder: 1,
      practicedCards: 3,
      totalCards: 10,
      masteredCards: 1,
      coveragePercent: 30,
      masteryPercent: 10,
      completed: false,
      sections: [
        {
          sectionId: "sec-a",
          courseId: "course-1",
          name: "一册",
          sortOrder: 1,
          practicedCards: 3,
          totalCards: 10,
          masteredCards: 1,
          coveragePercent: 30,
          masteryPercent: 10,
          completed: false,
          units: [
            { collectionId: "u1", name: "Unit 1 问候", sortOrder: 1, practicedCards: 3, totalCards: 10, masteredCards: 1, coveragePercent: 30, masteryPercent: 10, completed: false },
          ],
        },
      ],
    },
  ],
};

describe("buildStudentCatalogView 排序与只读结构", () => {
  it("课程/册次/单元按 sortOrder 升序（缺失为 0），归档/删除单元不展示", () => {
    const view = buildStudentCatalogView(catalog, "", undefined);
    expect(view.courses.map((c) => c.id)).toEqual(["course-1", "course-2"]);
    expect(view.courses[0].sections.map((s) => s.id)).toEqual(["sec-a"]);
    expect(view.courses[1].sections.map((s) => s.id)).toEqual(["sec-empty", "sec-b"]);
    expect(view.courses[1].sections[1].units.map((u) => u.id)).toEqual(["u4", "u3"]);
    expect(view.unassigned.map((u) => u.id)).toEqual(["u-free", "u-free2"]);
  });

  it("进度按传入的当前档案覆盖率映射：只有该档案的覆盖报告进入视图", () => {
    const view = buildStudentCatalogView(catalog, "", coverage);
    const unitU1 = view.courses[0].sections[0].units.find((u) => u.id === "u1");
    expect(unitU1?.progress).toMatchObject({ practicedCards: 3, totalCards: 10, masteredCards: 1 });
    const unitU4 = view.courses[1].sections[1].units.find((u) => u.id === "u4");
    expect(unitU4?.progress).toBeUndefined();
    expect(view.courses[0].progress).toMatchObject({ practicedCards: 3, totalCards: 10 });
  });

  it("视图模型不携带任何管理字段（无来源/标签/归档等管理动作数据）", () => {
    const view = buildStudentCatalogView(catalog, "", coverage);
    for (const course of view.courses) {
      for (const section of course.sections) {
        for (const unit of section.units) {
          expect(Object.keys(unit).sort()).toEqual(
            ["id", "name", "progress", "sortOrder", "unitCode"].sort(),
          );
        }
      }
    }
  });
});

describe("buildStudentCatalogView 单元搜索", () => {
  it("按单元名子串搜索（忽略大小写与首尾空格），只保留命中册次/课程或未归类", () => {
    const view = buildStudentCatalogView(catalog, "  animals ", undefined);
    expect(view.courses).toHaveLength(1);
    expect(view.courses[0].id).toBe("course-2");
    expect(view.courses[0].sections.map((s) => s.id)).toEqual(["sec-b"]);
    expect(view.courses[0].sections[0].units.map((u) => u.id)).toEqual(["u3"]);
    expect(view.unassigned).toEqual([]);
  });

  it("按单元编号也能搜到；中文名子串同样生效", () => {
    expect(buildStudentCatalogView(catalog, "u4", undefined).courses[0].sections[0].units.map((u) => u.id)).toEqual(["u4"]);
    const zh = buildStudentCatalogView(catalog, "数字", undefined);
    expect(zh.courses[0].sections[0].units.map((u) => u.id)).toEqual(["u2"]);
  });

  it("未归类单元可被搜到；无命中时返回空视图", () => {
    expect(buildStudentCatalogView(catalog, "自由", undefined).unassigned.map((u) => u.id)).toEqual(["u-free", "u-free2"]);
    const none = buildStudentCatalogView(catalog, "不存在的单元xyz", undefined);
    expect(none.courses).toEqual([]);
    expect(none.unassigned).toEqual([]);
  });

  it("空查询不做任何过滤", () => {
    const view = buildStudentCatalogView(catalog, "   ", undefined);
    expect(view.courses).toHaveLength(2);
    expect(view.unassigned).toHaveLength(2);
  });
});

describe("defaultExpandedSectionId 默认展开册次", () => {
  it("默认展开排序后第一本有单元的册次（跳过空册次）", () => {
    const view = buildStudentCatalogView(catalog, "", undefined);
    expect(defaultExpandedSectionId(view)).toBe("sec-a");
  });

  it("全部册次为空时无默认展开", () => {
    const emptyView = buildStudentCatalogView(
      { courses: [{ id: "c", name: "c", sections: [{ id: "s", name: "s", sortOrder: 0, collections: [] }] }], unassignedCollections: [] },
      "",
      undefined,
    );
    expect(defaultExpandedSectionId(emptyView)).toBeUndefined();
  });

  it("搜索视图下默认展开首个命中册次", () => {
    const view = buildStudentCatalogView(catalog, "animals", undefined);
    expect(defaultExpandedSectionId(view)).toBe("sec-b");
  });
});
