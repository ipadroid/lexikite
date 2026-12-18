import { expect, it } from "vitest";
import {
  MULTI_LEARNER_SCOPED_MESSAGE,
  assignmentScopeConflict,
} from "./assignmentCreateScope";

it("禁止多孩子提交到期/错题范围，并给出明确文案", () => {
  expect(assignmentScopeConflict("due", ["child-a", "child-b"])).toBe(MULTI_LEARNER_SCOPED_MESSAGE);
  expect(assignmentScopeConflict("mistakes", ["child-a", "child-b"])).toBe(
    MULTI_LEARNER_SCOPED_MESSAGE,
  );
  expect(MULTI_LEARNER_SCOPED_MESSAGE).toBe("到期词和错题练习需分别为每个孩子布置");
});

it("单孩子或全部范围不拦截多孩子提交", () => {
  expect(assignmentScopeConflict("due", ["child-a"])).toBeNull();
  expect(assignmentScopeConflict("mistakes", ["child-a"])).toBeNull();
  expect(assignmentScopeConflict("all", ["child-a", "child-b"])).toBeNull();
  expect(assignmentScopeConflict("all", ["child-a"])).toBeNull();
  // 无人选中由其它校验负责提示，scope 校验不重复拦截
  expect(assignmentScopeConflict("due", [])).toBeNull();
  expect(assignmentScopeConflict("mistakes", [])).toBeNull();
});
