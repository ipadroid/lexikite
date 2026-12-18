import { expect, it } from "vitest";
import {
  isExamLocked,
  isMainExamSessionLocked,
  type LockAssignment,
} from "./assignmentLock";

const learnerId = "child-a";

function assignment(overrides: Partial<LockAssignment> = {}): LockAssignment {
  return {
    id: "assignment-1",
    examMode: true,
    withdrawn: false,
    targets: [{ learnerId, status: "in_progress", runId: "run-1" }],
    ...overrides,
  };
}

it("locks only while the current learner's exam main run is in progress", () => {
  expect(isExamLocked([assignment()], learnerId)).toBe(true);
  // 尚未开始的测验不锁
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId, status: "pending" }] })],
      learnerId,
    ),
  ).toBe(false);
  // 已完成的测验不锁
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId, status: "completed", runId: "run-1", completedAt: "2026-12-10T00:00:00Z" }] })],
      learnerId,
    ),
  ).toBe(false);
});

it("does not lock for ordinary (non-exam) assignments in progress", () => {
  expect(isExamLocked([assignment({ examMode: false })], learnerId)).toBe(false);
  expect(
    isExamLocked(
      [assignment({ examMode: false, targets: [{ learnerId, status: "in_progress", runId: "run-1" }] })],
      learnerId,
    ),
  ).toBe(false);
  const noExamFlag: LockAssignment = {
    id: "assignment-2",
    targets: [{ learnerId, status: "in_progress", runId: "run-2" }],
  };
  expect(isExamLocked([noExamFlag], learnerId)).toBe(false);
});

it("does not lock withdrawn exams or another learner's exam", () => {
  expect(isExamLocked([assignment({ withdrawn: true })], learnerId)).toBe(false);
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId: "child-b", status: "in_progress", runId: "run-9" }] })],
      learnerId,
    ),
  ).toBe(false);
  expect(isExamLocked([assignment()], "")).toBe(false);
  expect(isExamLocked([], learnerId)).toBe(false);
});

it("keeps an started overdue exam locked, but not an unstarted overdue one", () => {
  // 服务端超期优先返回 overdue；只要主 run 已开始且未完成，仍可继续作答，不应解锁
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId, status: "overdue", runId: "run-1" }] })],
      learnerId,
    ),
  ).toBe(true);
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId, status: "overdue" }] })],
      learnerId,
    ),
  ).toBe(false);
});

it("does not lock navigation during mistake retry of an exam", () => {
  // 主 run 已完成后 target 为 completed，错题重练不自动锁导航
  expect(
    isExamLocked(
      [assignment({ targets: [{ learnerId, status: "completed", runId: "run-1", completedAt: "2026-12-10T00:00:00Z" }] })],
      learnerId,
    ),
  ).toBe(false);
  const mainRun = { question: { heading: "苹果" }, retryOf: "" };
  const retryRun = { question: { heading: "苹果" }, retryOf: "run-1" };
  expect(isMainExamSessionLocked({ assignment: assignment(), run: mainRun })).toBe(true);
  expect(isMainExamSessionLocked({ assignment: assignment(), run: retryRun })).toBe(false);
  expect(
    isMainExamSessionLocked({ assignment: assignment({ examMode: false }), run: mainRun }),
  ).toBe(false);
  expect(isMainExamSessionLocked(undefined)).toBe(false);
});
