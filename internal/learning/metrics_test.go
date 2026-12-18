package learning

import "testing"

func ptrVal(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

// 表驱动迁入：口径与 cmd/api 原 TestLearningMetricsTypingAndDifferentExcludedFromDenominator 一致。
func TestMetricsTable(t *testing.T) {
	cases := []struct {
		name          string
		results       []string
		answered      int
		assessed      int
		typing        int
		different     int
		correct       int
		accuracy      float64 // -1 表示 nil
		legacyAccur   float64
		legacyCorrect int
	}{
		{"5typing+5错", []string{"completed", "completed", "completed", "completed", "completed", "incorrect", "incorrect", "incorrect", "incorrect", "incorrect"}, 10, 5, 5, 0, 0, 0, 50, 5},
		{"仅typing准确率空", []string{"completed", "completed"}, 2, 0, 2, 0, 0, -1, 100, 2},
		{"different单独计数", []string{"correct", "correct", "correct", "assisted", "different"}, 5, 4, 0, 1, 3, 75, 60, 3},
		{"空", nil, 0, 0, 0, 0, 0, -1, -1, 0},
		{"revealed入分母", []string{"correct", "revealed"}, 2, 2, 0, 0, 1, 50, 50, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var m Metrics
			for _, r := range tc.results {
				m.Add(r)
			}
			if m.MetricVersion != 2 {
				// 空指标 Recalc 未跑时 version 为 0 是既有语义；有结果必为 2。
				if len(tc.results) > 0 {
					t.Fatalf("MetricVersion=%d want 2", m.MetricVersion)
				}
			}
			if m.Answered != tc.answered || m.Assessed != tc.assessed || m.Typing != tc.typing || m.Different != tc.different || m.Correct != tc.correct || m.LegacyCorrect != tc.legacyCorrect {
				t.Fatalf("计数不符: %+v", m)
			}
			if ptrVal(m.Accuracy) != tc.accuracy {
				t.Fatalf("Accuracy=%v want %v (%+v)", ptrVal(m.Accuracy), tc.accuracy, m)
			}
			if ptrVal(m.LegacyAccuracy) != tc.legacyAccur {
				t.Fatalf("LegacyAccuracy=%v want %v (%+v)", ptrVal(m.LegacyAccuracy), tc.legacyAccur, m)
			}
		})
	}
}

func TestMetricsAddMetricsAndRound(t *testing.T) {
	var a, b Metrics
	a.Add("correct")
	b.Add("incorrect")
	b.Add("completed")
	a.AddMetrics(b)
	if a.Answered != 3 || a.Assessed != 2 || a.Typing != 1 || ptrVal(a.Accuracy) != 50 {
		t.Fatalf("AddMetrics 不符: %+v", a)
	}
	if got := RoundOneDecimal(66.666); got != 66.7 {
		t.Fatalf("RoundOneDecimal(66.666)=%v want 66.7", got)
	}
	if got := RoundOneDecimal(50); got != 50 {
		t.Fatalf("RoundOneDecimal(50)=%v", got)
	}
}
