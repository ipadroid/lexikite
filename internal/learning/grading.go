// Package learning 收纳可独立测试的纯学习逻辑（判分、指标聚合与复习调度）。
// 本包只依赖标准库，不依赖存储/HTTP 类型；调用方用快照类型传入判分所需字段。
package learning

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// CardSnapshot 是判分所需的卡片快照（不含存储层其余字段）。
type CardSnapshot struct {
	Word    string
	Meaning string
	Type    string
	Answers []string
}

// AttemptSnapshot 是判分所需的作答快照（不含存储层其余字段）。
type AttemptSnapshot struct {
	Answer   string
	Hint     bool
	Revealed bool
	Mode     string
}

// 判分规则版本：V1 为历史语义（保留 GradeV1），V2 为当前语义。
// 新作答默认写当前版本；显式提交的 1/2 按其版本判分，历史作答不重判；未知版本拒绝。
const (
	GradingRuleVersionV1 = 1
	GradingRuleVersionV2 = 2
	// CurrentGradingRuleVersion 新作答（未显式指定版本）默认使用的版本。
	CurrentGradingRuleVersion = GradingRuleVersionV2
)

var ErrUnknownGradingRuleVersion = errors.New("不支持的判分规则版本")

// NormalizeGradingRuleVersion 将作答携带的版本归一为可判分版本：
// 0（未填）视为新作答，取当前版本；1/2 原样；其余拒绝。
func NormalizeGradingRuleVersion(version int) (int, error) {
	switch version {
	case 0:
		return CurrentGradingRuleVersion, nil
	case GradingRuleVersionV1, GradingRuleVersionV2:
		return version, nil
	default:
		return 0, fmt.Errorf("%w: %d", ErrUnknownGradingRuleVersion, version)
	}
}

// GradeVersion 按明确版本分发判分。未知版本返回 ErrUnknownGradingRuleVersion。
func GradeVersion(card CardSnapshot, attempt AttemptSnapshot, version int) (string, error) {
	switch version {
	case GradingRuleVersionV1:
		return GradeV1(card, attempt), nil
	case GradingRuleVersionV2:
		return GradeV2(card, attempt), nil
	default:
		return "", fmt.Errorf("%w: %d", ErrUnknownGradingRuleVersion, version)
	}
}

// Grade 为 V1 兼容入口：保留历史调用语义；新代码应使用 GradeVersion。
func Grade(card CardSnapshot, attempt AttemptSnapshot) string { return GradeV1(card, attempt) }

func NormalizeAnswer(value string) string {
	value = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(value), "’", "'"), "‘", "'"))
	value = strings.TrimRight(value, ".!?。！？")
	return strings.Join(strings.Fields(value), " ")
}

var englishPartOfSpeech = regexp.MustCompile(`(?i)^(?:[a-z]{1,8}\.[\s\p{Z}\x{0085}\x{000B}]*)+`)

func NormalizeChineseAnswer(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("，,。.!！?？、；;：:", r) {
			return -1
		}
		return unicode.ToLower(r)
	}, value)
}

func ChineseAnswers(card CardSnapshot) []string {
	accepted := []string{card.Meaning}
	if card.Type == "word" {
		for _, sense := range strings.FieldsFunc(card.Meaning, func(r rune) bool {
			return strings.ContainsRune("\r\n，,、；;/", r)
		}) {
			accepted = append(accepted, englishPartOfSpeech.ReplaceAllString(strings.TrimSpace(sense), ""))
		}
	}
	return accepted
}

// GradeV1 为历史判分语义（吞掉句末标点、不展开缩写、单词性在分隔符之后清除），
// 仅用于历史作答与显式 V1 版本；新作答走 GradeVersion。
func GradeV1(card CardSnapshot, attempt AttemptSnapshot) string {
	if attempt.Revealed {
		return "revealed"
	}
	normalize := NormalizeAnswer
	var accepted []string
	if attempt.Mode == "en-to-zh" {
		normalize = NormalizeChineseAnswer
		accepted = ChineseAnswers(card)
	} else {
		accepted = append([]string{card.Word}, card.Answers...)
	}
	answer := normalize(attempt.Answer)
	for _, candidate := range accepted {
		if answer != "" && answer == normalize(candidate) {
			if attempt.Hint {
				return "assisted"
			}
			return "correct"
		}
	}
	if card.Type == "sentence" {
		return "different"
	}
	return "incorrect"
}

var compoundPOS = regexp.MustCompile(`(?i)^(?:[a-z]{1,8}\.(?:\s*[&/]\s*[a-z]{1,8}\.)*\s*)+`)

// explicitContractions 仅在句子翻译题中无歧义展开的缩写；he's/it’s 等可能多义的缩写不展开。
var explicitContractions = map[string]string{
	"i'm": "i am", "you're": "you are", "we're": "we are", "they're": "they are",
	"don't": "do not", "doesn't": "does not", "didn't": "did not", "can't": "cannot",
	"won't": "will not", "isn't": "is not", "aren't": "are not",
}

// NormalizeEnglishV2：弯引号统一、仅结尾句号可省、问号/感叹号保留；
// 仅翻译宽松模式（allowContractions）下逗号视为空格并展开明确缩写。
func NormalizeEnglishV2(value string, allowContractions bool) string {
	value = strings.ToLower(strings.TrimSpace(strings.NewReplacer("’", "'", "‘", "'").Replace(value)))
	value = strings.TrimRight(value, ".。")
	if allowContractions {
		value = strings.ReplaceAll(value, ",", " ")
	}
	words := strings.Fields(value)
	if allowContractions {
		for i, w := range words {
			if expanded, ok := explicitContractions[w]; ok {
				words[i] = expanded
			}
		}
	}
	return strings.Join(words, " ")
}

// ChineseAnswersV2：先按主要分隔符拆 sense，再整体清除复合词性前缀，最后按 / 拆 term。
// 不删除括号内容：括号限定语可能改变意义（苹果（公司）≠苹果（水果）、（不）可以≠可以）。
func ChineseAnswersV2(card CardSnapshot) []string {
	if card.Type != "word" {
		return []string{card.Meaning}
	}
	out := []string{card.Meaning}
	for _, sense := range strings.FieldsFunc(card.Meaning, func(r rune) bool {
		return strings.ContainsRune("\r\n，,、；;", r)
	}) {
		cleaned := strings.TrimSpace(compoundPOS.ReplaceAllString(strings.TrimSpace(sense), ""))
		for _, term := range strings.Split(cleaned, "/") {
			if term = strings.TrimSpace(term); term != "" {
				out = append(out, term)
			}
		}
	}
	return out
}

func GradeV2(card CardSnapshot, attempt AttemptSnapshot) string {
	if attempt.Revealed {
		return "revealed"
	}
	normalize := func(s string) string {
		return NormalizeEnglishV2(s, card.Type == "sentence" && attempt.Mode == "translate")
	}
	accepted := append([]string{card.Word}, card.Answers...)
	if attempt.Mode == "en-to-zh" {
		normalize = NormalizeChineseAnswer
		accepted = ChineseAnswersV2(card)
	}
	actual := normalize(attempt.Answer)
	for _, candidate := range accepted {
		if actual != "" && actual == normalize(candidate) {
			if attempt.Hint {
				return "assisted"
			}
			return "correct"
		}
	}
	if card.Type == "sentence" {
		return "different"
	}
	return "incorrect"
}
