import { describe, expect, it } from "vitest";
import { spellingDiff, type DiffCell } from "./spellingDiff";

function reconstruct(cells: DiffCell[]) {
  const pick = (which: "expected" | "actual") =>
    cells
      .filter((c) => c.kind === "equal" || (which === "expected" ? c.kind === "missing" || c.kind === "replace" : c.kind === "extra" || c.kind === "replace"))
      .map((c) => c[which] ?? "")
      .join("");
  return { expected: pick("expected"), actual: pick("actual") };
}

const normalize = (s: string) => s.trim().toLowerCase().replace(/[’‘]/g, "'");

describe("spellingDiff", () => {
  it("reports a missing letter for butterfly / buterfly", () => {
    const cells = spellingDiff("butterfly", "buterfly");
    expect(cells.filter((c) => c.kind === "missing")).toEqual([{ kind: "missing", expected: "t" }]);
    expect(reconstruct(cells)).toEqual({ expected: "butterfly", actual: "buterfly" });
  });

  it("reports an extra letter for apple / appple", () => {
    const cells = spellingDiff("apple", "appple");
    expect(cells.filter((c) => c.kind === "extra")).toEqual([{ kind: "extra", actual: "p" }]);
    expect(reconstruct(cells)).toEqual({ expected: "apple", actual: "appple" });
  });

  it("reports a replacement for cat / cut", () => {
    const cells = spellingDiff("cat", "cut");
    expect(cells.filter((c) => c.kind === "replace")).toEqual([
      { kind: "replace", expected: "a", actual: "u" },
    ]);
    expect(reconstruct(cells)).toEqual({ expected: "cat", actual: "cut" });
  });

  it("marks every letter missing for an empty answer", () => {
    const cells = spellingDiff("cat", "");
    expect(cells).toEqual([
      { kind: "missing", expected: "c" },
      { kind: "missing", expected: "a" },
      { kind: "missing", expected: "t" },
    ]);
    expect(reconstruct(cells)).toEqual({ expected: "cat", actual: "" });
  });

  it("returns no cells when both are empty and all-equal for identical words", () => {
    expect(spellingDiff("", "")).toEqual([]);
    const cells = spellingDiff("apple", "apple");
    expect(cells.every((c) => c.kind === "equal")).toBe(true);
    expect(reconstruct(cells)).toEqual({ expected: "apple", actual: "apple" });
  });

  it("does not compute a diff beyond 60 characters", () => {
    expect(spellingDiff("x".repeat(61), "x".repeat(61))).toEqual([]);
    expect(spellingDiff("x".repeat(60), "x".repeat(61))).toEqual([]);
    expect(spellingDiff("x".repeat(61), "x")).toEqual([]);
  });

  it("normalizes case, surrounding spaces and curly apostrophes", () => {
    const byCase = spellingDiff("  Butterfly ", "BUTERFLY");
    expect(byCase.filter((c) => c.kind === "missing")).toEqual([{ kind: "missing", expected: "t" }]);
    expect(reconstruct(byCase)).toEqual({ expected: "butterfly", actual: "buterfly" });

    const curly = spellingDiff("don’t", "dont");
    expect(curly.filter((c) => c.kind === "missing")).toEqual([{ kind: "missing", expected: "'" }]);
    expect(reconstruct(curly)).toEqual({ expected: normalize("don’t"), actual: "dont" });
  });
});
