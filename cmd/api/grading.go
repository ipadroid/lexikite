package main

import "wordcard/internal/learning"

// 判分规则版本：V1 为历史语义（保留 gradeV1），V2 为当前语义。
// 新作答默认写当前版本；显式提交的 1/2 按其版本判分，历史作答不重判；未知版本拒绝。
// 实现已迁入 internal/learning，本文件仅保留与基线同名的包装入口与类型转换。
const (
	gradingRuleVersionV1 = learning.GradingRuleVersionV1
	gradingRuleVersionV2 = learning.GradingRuleVersionV2
	// currentGradingRuleVersion 新作答（未显式指定版本）默认使用的版本。
	currentGradingRuleVersion = learning.CurrentGradingRuleVersion
)

var errUnknownGradingRuleVersion = learning.ErrUnknownGradingRuleVersion

func cardSnapshot(card Card) learning.CardSnapshot {
	return learning.CardSnapshot{Word: card.Word, Meaning: card.Meaning, Type: card.Type, Answers: card.Answers}
}

func attemptSnapshot(attempt Attempt) learning.AttemptSnapshot {
	return learning.AttemptSnapshot{Answer: attempt.Answer, Hint: attempt.Hint, Revealed: attempt.Revealed, Mode: attempt.Mode}
}

// normalizeGradingRuleVersion 将作答携带的版本归一为可判分版本：
// 0（未填）视为新作答，取当前版本；1/2 原样；其余拒绝。
func normalizeGradingRuleVersion(version int) (int, error) {
	return learning.NormalizeGradingRuleVersion(version)
}

// gradeVersion 按明确版本分发判分。未知版本返回 errUnknownGradingRuleVersion。
func gradeVersion(card Card, attempt Attempt, version int) (string, error) {
	return learning.GradeVersion(cardSnapshot(card), attemptSnapshot(attempt), version)
}

func gradeV2(card Card, attempt Attempt) string {
	return learning.GradeV2(cardSnapshot(card), attemptSnapshot(attempt))
}

// gradeV1 为历史判分语义，仅用于历史作答与显式 V1 版本；新作答走 gradeVersion。
func gradeV1(card Card, attempt Attempt) string {
	return learning.GradeV1(cardSnapshot(card), attemptSnapshot(attempt))
}

// grade 为 V1 兼容入口：保留历史调用点与既有测试语义；新代码应使用 gradeVersion。
func grade(card Card, attempt Attempt) string { return gradeV1(card, attempt) }

func normalizeEnglishV2(value string, allowContractions bool) string {
	return learning.NormalizeEnglishV2(value, allowContractions)
}

func chineseAnswersV2(card Card) []string {
	return learning.ChineseAnswersV2(cardSnapshot(card))
}

func normalizeAnswer(value string) string {
	return learning.NormalizeAnswer(value)
}

func normalizeChineseAnswer(value string) string {
	return learning.NormalizeChineseAnswer(value)
}

func chineseAnswers(card Card) []string {
	return learning.ChineseAnswers(cardSnapshot(card))
}
