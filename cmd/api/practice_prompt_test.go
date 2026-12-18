package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// answerKind 为 prompt 附加字段：按卡片类型赋值，听写题面不得泄露答案本身。
func TestBuildPracticePromptAnswerKind(t *testing.T) {
	wordCard := Card{ID: "w1", Word: "apple", Meaning: "苹果", Type: "word", Emoji: "🍎"}
	if got := buildPracticePrompt(practicePaperQuestion{Card: wordCard, Mode: "translate"}).AnswerKind; got != "word" {
		t.Fatalf("word card answerKind = %q, want word", got)
	}

	sentenceCard := Card{ID: "s1", Word: "I like apples every day.", Meaning: "我每天都喜欢苹果。", Type: "sentence"}
	prompt := buildPracticePrompt(practicePaperQuestion{Card: sentenceCard, Mode: "dictation"})
	if prompt.AnswerKind != "sentence" {
		t.Fatalf("sentence card answerKind = %q, want sentence", prompt.AnswerKind)
	}
	if strings.Contains(prompt.Heading, sentenceCard.Word) {
		t.Fatalf("dictation heading leaked the answer: %q", prompt.Heading)
	}

	typing := buildPracticePrompt(practicePaperQuestion{Card: wordCard, Mode: "typing"})
	if typing.AnswerKind != "word" {
		t.Fatalf("typing answerKind = %q, want word", typing.AnswerKind)
	}

	// 英译中提示按 V2 中文候选取首义项开头（复合词性前缀已清理，不再提示词性字母）。
	posCard := Card{ID: "w2", Word: "run", Meaning: "vi.&vt. 跑；走", Type: "word"}
	if got := buildPracticePrompt(practicePaperQuestion{Card: posCard, Mode: "en-to-zh"}).Hint; got != "中文参考答案开头是 “跑”。" {
		t.Fatalf("en-to-zh hint = %q, want first cleaned sense character", got)
	}

	// JSON 字段名 answerKind 出现在序列化结果中（前端 paperPracticeTypes 同步）。
	if data, err := json.Marshal(prompt); err != nil || !strings.Contains(string(data), `"answerKind":"sentence"`) {
		t.Fatalf("serialized prompt missing answerKind: %s err=%v", data, err)
	}

	// cardId 同步输出当前题卡片 ID（收藏星形跟随当前题）；typing 分支同样带 cardId（前端不渲染不影响）。
	if prompt.CardID != sentenceCard.ID {
		t.Fatalf("prompt cardId = %q, want %q", prompt.CardID, sentenceCard.ID)
	}
	if typing.CardID != wordCard.ID {
		t.Fatalf("typing prompt cardId = %q, want %q", typing.CardID, wordCard.ID)
	}
	if data, err := json.Marshal(prompt); err != nil || !strings.Contains(string(data), `"cardId":"s1"`) {
		t.Fatalf("serialized prompt missing cardId: %s err=%v", data, err)
	}
}
