import { describe, expect, it } from "vitest";
import type { CourseCatalogResponse } from "./courseCatalogLocal";
import type { Collection } from "./types";
import {
  buildUnitScopeModel,
  resolveUnitScopeDisplayName,
  unitScopeDisplayName,
  unitScopeSubLabel,
} from "./unitScopePickerModel";

function collection(partial: Partial<Collection> & { id: string }): Collection {
  return { name: partial.id, description: "", archived: false, ...partial };
}

const catalog: CourseCatalogResponse = {
  courses: [
    {
      id: "c1",
      name: "人教版 PEP 小学英语",
      sortOrder: 0,
      sections: [
        {
          id: "s1",
          courseId: "c1",
          name: "三年级上册",
          code: "3A",
          sortOrder: 0,
          collections: [
            collection({ id: "u1", name: "Unit 1 Hello!", unitCode: "U1" }),
            collection({ id: "u2", name: "Unit 2 Colours", unitCode: "U2" }),
            collection({ id: "u-arch", name: "归档单元", archived: true }),
          ],
        },
        {
          id: "s2",
          courseId: "c1",
          name: "三年级下册",
          sortOrder: 1,
          collections: [collection({ id: "u3", name: "Unit 1 Welcome back" })],
        },
      ],
    },
  ],
  unassignedCollections: [collection({ id: "free1", name: "自然拼读高频词" })],
};

const allCollections = [
  ...catalog.courses[0].sections.flatMap((s) => s.collections),
  ...catalog.unassignedCollections,
  collection({ id: "free2", name: "期末句型" }),
  collection({ id: "gone", name: "已删", deleted: true }),
];

describe("单元显示名口径（册 + 单元）", () => {
  it("册代码优先：3A · Unit 1 Hello!，小字为册代码 · 单元编号", () => {
    expect(unitScopeDisplayName("Unit 1 Hello!", "3A")).toBe("3A · Unit 1 Hello!");
    expect(unitScopeSubLabel("3A", "U1")).toBe("3A · U1");
    expect(unitScopeSubLabel(undefined, "U1")).toBe("U1");
    expect(unitScopeSubLabel("3A", undefined)).toBe("3A");
    expect(unitScopeDisplayName("自由卡片库", undefined)).toBe("自由卡片库");
  });

  it("分组按教材→册→单元，归档/已删不列，卡数透传", () => {
    const counts = new Map([["u1", 18], ["free1", 30]]);
    const model = buildUnitScopeModel(catalog, allCollections, counts);
    expect(model.courses).toHaveLength(1);
    expect(model.courses[0].courseName).toBe("人教版 PEP 小学英语");
    expect(model.courses[0].sections.map((s) => s.units.map((u) => u.collectionId))).toEqual([
      ["u1", "u2"],
      ["u3"],
    ]);
    expect(model.courses[0].sections[0].units[0]).toMatchObject({
      displayName: "3A · Unit 1 Hello!",
      subLabel: "3A · U1",
      cardCount: 18,
    });
    // 无册代码时显示名回退册名
    expect(model.courses[0].sections[1].units[0].displayName).toBe("三年级下册 · Unit 1 Welcome back");
    // 未归类 = 目录未归类 + 本地未挂册者，去重且不含已删
    expect(model.unassigned.map((u) => u.collectionId)).toEqual(["free1", "free2"]);
    expect(model.unassigned[0].cardCount).toBe(30);
  });

  it("每个可选卡片库恰出现一次", () => {
    const model = buildUnitScopeModel(catalog, allCollections);
    const ids = [
      ...model.courses.flatMap((c) => c.sections.flatMap((s) => s.units.map((u) => u.collectionId))),
      ...model.unassigned.map((u) => u.collectionId),
    ];
    expect(new Set(ids).size).toBe(ids.length);
    expect(ids).not.toContain("u-arch");
    expect(ids).not.toContain("gone");
  });

  it("目录不可用时全部可选卡片库进未归类桶（降级仍可选）", () => {
    const model = buildUnitScopeModel(null, allCollections);
    expect(model.courses).toEqual([]);
    expect(model.unassigned.map((u) => u.collectionId)).toEqual([
      "u1", "u2", "u3", "free1", "free2",
    ]);
  });
});

describe("当前范围显示名解析", () => {
  it("快捷范围固定文案", () => {
    expect(resolveUnitScopeDisplayName("all", catalog, allCollections)).toBe("全部卡片库");
    expect(resolveUnitScopeDisplayName("unassigned", catalog, allCollections)).toBe("未分组");
  });

  it("目录内单元用册+单元名，目录缺失回退卡片库名，未知回退泛称", () => {
    expect(resolveUnitScopeDisplayName("u1", catalog, allCollections)).toBe("3A · Unit 1 Hello!");
    expect(resolveUnitScopeDisplayName("free2", catalog, allCollections)).toBe("期末句型");
    expect(resolveUnitScopeDisplayName("u1", null, allCollections)).toBe("Unit 1 Hello!");
    expect(resolveUnitScopeDisplayName("missing", catalog, allCollections)).toBe("卡片库");
  });
});
