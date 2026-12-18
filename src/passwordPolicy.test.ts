import { describe, expect, it } from "vitest";
import {
  validateCaptchaCode,
  validateConfirmPassword,
  validateEmail,
  validateEmailCode,
  validateOptionalPhone,
  validatePassword,
  validateUsername,
} from "./passwordPolicy";

describe("passwordPolicy", () => {
  it("accepts 8-16 character passwords with letters, digits, and special characters", () => {
    expect(validatePassword("Abc123!@")).toBe("");
    expect(validatePassword("Wordy-2026#ok")).toBe("");
    expect(validatePassword("A1!4567890123456")).toBe("");
  });

  it("rejects passwords violating length, composition, or whitespace rules with clear guidance", () => {
    expect(validatePassword("Ab1!567")).toContain("8–16");
    expect(validatePassword("Ab1!5678901234567")).toContain("8–16");
    expect(validatePassword("abcdefg1")).toContain("特殊字符");
    expect(validatePassword("abcdefg!")).toContain("数字");
    expect(validatePassword("1234567!")).toContain("字母");
    expect(validatePassword("Abc 123!")).toContain("空格");
  });

  it("validates confirm password, username, email, phone, and verification codes", () => {
    expect(validateConfirmPassword("Abc123!@", "Abc123!@")).toBe("");
    expect(validateConfirmPassword("Abc123!@", "Abc123!#")).toContain("不一致");

    expect(validateUsername("user_01", true)).toBe("");
    expect(validateUsername("ab", true)).not.toBe("");
    expect(validateUsername("", false)).not.toBe("");

    expect(validateEmail("parent@example.com")).toBe("");
    expect(validateEmail("invalid-email")).not.toBe("");

    expect(validateOptionalPhone("")).toBe("");
    expect(validateOptionalPhone("   ")).toBe("");
    expect(validateOptionalPhone("13800138000")).toBe("");
    expect(validateOptionalPhone("12345678901")).not.toBe("");
    expect(validateOptionalPhone("1380013800")).not.toBe("");

    expect(validateCaptchaCode("12345")).toBe("");
    expect(validateCaptchaCode("123")).not.toBe("");
    expect(validateEmailCode("123456")).toBe("");
    expect(validateEmailCode("12345")).not.toBe("");
  });
});
