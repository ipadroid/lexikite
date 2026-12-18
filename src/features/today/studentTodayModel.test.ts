import { describe, expect, it } from "vitest";
import {
  pendingAssignmentCount,
  todayPrimary,
  type TodayInput,
} from "./studentTodayModel";

const base: TodayInput = {
  examRun: false,
  resumeStudy: false,
  pendingAssignments: 0,
  dueReview: 0,
  newWords: 0,
  hasContent: true,
};

describe("todayPrimary 主行动优先级", () => {
  it("进行中测验优先于一切", () => {
    expect(
      todayPrimary({
        ...base,
        examRun: true,
        resumeStudy: true,
        pendingAssignments: 3,
        dueReview: 5,
        newWords: 5,
      }),
    ).toBe("resume-exam");
  });

  it("可恢复学习会话次优先", () => {
    expect(
      todayPrimary({ ...base, resumeStudy: true, pendingAssignments: 2, dueReview: 4 }),
    ).toBe("resume-study");
  });

  it("待办家庭任务优先于到期复习", () => {
    expect(todayPrimary({ ...base, pendingAssignments: 1, dueReview: 6 })).toBe("assignment");
  });

  it("到期复习优先于新词", () => {
    expect(todayPrimary({ ...base, dueReview: 3, newWords: 5 })).toBe("review");
  });

  it("无到期与待办时引导学新词", () => {
    expect(todayPrimary({ ...base, newWords: 5 })).toBe("new-words");
  });

  it("有内容且全部清空时显示已完成", () => {
    expect(todayPrimary(base)).toBe("done");
  });

  it("无教材内容时显示无内容而非已完成", () => {
    expect(todayPrimary({ ...base, hasContent: false })).toBe("no-content");
  });
});

describe("pendingAssignmentCount", () => {
  const items = [
    {
      id: "a1",
      withdrawn: false,
      targets: [
        { learnerId: "kid-1", status: "pending" },
        { learnerId: "kid-2", status: "pending" },
      ],
    },
    {
      id: "a2",
      withdrawn: false,
      targets: [{ learnerId: "kid-1", status: "completed" }],
    },
    {
      id: "a3",
      withdrawn: true,
      targets: [{ learnerId: "kid-1", status: "pending" }],
    },
    {
      id: "a4",
      withdrawn: false,
      targets: [{ learnerId: "kid-1", status: "in_progress" }],
    },
    {
      id: "a5",
      withdrawn: false,
      targets: [{ learnerId: "kid-1", status: "overdue" }],
    },
  ];

  it("只统计当前档案未完成且未撤回的任务", () => {
    expect(pendingAssignmentCount(items, "kid-1")).toBe(3);
    expect(pendingAssignmentCount(items, "kid-2")).toBe(1);
  });

  it("无档案时为零", () => {
    expect(pendingAssignmentCount(items, "")).toBe(0);
  });
});
