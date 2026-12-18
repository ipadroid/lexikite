package learning

import "testing"

// 核心案例集：选自 testdata/grading-v2.json 的代表性条目（非全量复制；
// 全量 29 例继续由 cmd/api 经包装入口跑共享 fixtures 作回归门）。
// 路径说明：internal/learning 与 cmd/api 同为根目录下深度 2，
// 若包内日后读同一 fixtures 应使用 ../../testdata/grading-v2.json，本测试不读文件。
func TestGradeVersionCoreCases(t *testing.T) {
	cases := []struct {
		name    string
		version int
		card    CardSnapshot
		attempt AttemptSnapshot
		want    string
	}{
		{"V2复合词性清除", 2, CardSnapshot{Type: "word", Word: "run", Meaning: "vi.&vt. 跑"}, AttemptSnapshot{Mode: "en-to-zh", Answer: "跑"}, "correct"},
		{"V2括号限定不删", 2, CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果（水果）"}, AttemptSnapshot{Mode: "en-to-zh", Answer: "苹果"}, "incorrect"},
		{"V2翻译缩写展开", 2, CardSnapshot{Type: "sentence", Word: "I am happy.", Meaning: "我很开心。"}, AttemptSnapshot{Mode: "translate", Answer: "I'm happy"}, "correct"},
		{"V2听写缩写不展开", 2, CardSnapshot{Type: "sentence", Word: "I am happy.", Meaning: "我很开心。"}, AttemptSnapshot{Mode: "dictation", Answer: "I'm happy"}, "different"},
		{"V2翻译逗号可省", 2, CardSnapshot{Type: "sentence", Word: "Every day, I eat an apple."}, AttemptSnapshot{Mode: "translate", Answer: "Every day I eat an apple."}, "correct"},
		{"V2问号保留", 2, CardSnapshot{Type: "sentence", Word: "Are you happy?"}, AttemptSnapshot{Mode: "translate", Answer: "Are you happy."}, "different"},
		{"V2句号可省", 2, CardSnapshot{Type: "sentence", Word: "I am happy."}, AttemptSnapshot{Mode: "translate", Answer: "I am happy"}, "correct"},
		{"V2hint为assisted", 2, CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果"}, AttemptSnapshot{Mode: "translate", Answer: "apple", Hint: true}, "assisted"},
		{"V2revealed优先", 2, CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果"}, AttemptSnapshot{Mode: "translate", Answer: "wrong", Hint: true, Revealed: true}, "revealed"},
		{"V2句子不同为different", 2, CardSnapshot{Type: "sentence", Word: "I eat an apple."}, AttemptSnapshot{Mode: "translate", Answer: "I drink water."}, "different"},
		{"V1感叹号被吞", 1, CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果"}, AttemptSnapshot{Mode: "translate", Answer: "APPLE!"}, "correct"},
		{"V2感叹号保留", 2, CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果"}, AttemptSnapshot{Mode: "translate", Answer: "APPLE!"}, "incorrect"},
		{"V1不展开缩写", 1, CardSnapshot{Type: "sentence", Word: "I am happy."}, AttemptSnapshot{Mode: "translate", Answer: "I'm happy"}, "different"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GradeVersion(tc.card, tc.attempt, tc.version)
			if err != nil {
				t.Fatalf("GradeVersion err=%v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizeGradingRuleVersionAndUnknown(t *testing.T) {
	for in, want := range map[int]int{0: CurrentGradingRuleVersion, 1: GradingRuleVersionV1, 2: GradingRuleVersionV2} {
		got, err := NormalizeGradingRuleVersion(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeGradingRuleVersion(%d)=%d,%v want %d", in, got, err, want)
		}
	}
	if CurrentGradingRuleVersion != 2 {
		t.Fatalf("CurrentGradingRuleVersion 应为 2, got %d", CurrentGradingRuleVersion)
	}
	card := CardSnapshot{Type: "word", Word: "apple", Meaning: "苹果"}
	for _, v := range []int{-1, 3, 99} {
		if _, err := GradeVersion(card, AttemptSnapshot{Mode: "translate", Answer: "apple"}, v); err == nil {
			t.Errorf("GradeVersion(%d) 应拒绝", v)
		}
		if _, err := NormalizeGradingRuleVersion(v); err == nil {
			t.Errorf("NormalizeGradingRuleVersion(%d) 应拒绝", v)
		}
	}
}

func TestNormalizeHelpersTrimRight(t *testing.T) {
	// V2 仅结尾句号可省（TrimRight ".。"），问号/感叹号保留。
	if got := NormalizeEnglishV2("Apple.。", false); got != "apple" {
		t.Fatalf("NormalizeEnglishV2 句号 TrimRight: got %q", got)
	}
	if got := NormalizeEnglishV2("Apple?", false); got != "apple?" {
		t.Fatalf("NormalizeEnglishV2 问号应保留: got %q", got)
	}
	// V1 吞掉句末 .!?。！？ 全部。
	if got := NormalizeAnswer("Apple!?。"); got != "apple" {
		t.Fatalf("NormalizeAnswer(V1) TrimRight: got %q", got)
	}
	if got := NormalizeChineseAnswer("苹 果。"); got != "苹果" {
		t.Fatalf("NormalizeChineseAnswer: got %q", got)
	}
}
