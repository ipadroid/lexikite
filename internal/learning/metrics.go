package learning

// Metrics 统一统计口径（metricVersion=2）：
// 客观正确率分母 assessed = correct+assisted+incorrect+revealed；
// different（待核对）与 typing(completed) 不入分母、不推进掌握。
// 分母为 0 时 independentAccuracy 为 nil（JSON null），不显示 0/100。
// LegacyCorrect/LegacyAccuracy 保留旧口径（completed 计为正确、分母为全部已答）并存一版。
type Metrics struct {
	Answered       int      `json:"answered"`
	Correct        int      `json:"independentCorrect"`
	Assisted       int      `json:"assisted"`
	Incorrect      int      `json:"incorrect"`
	Revealed       int      `json:"revealed"`
	Different      int      `json:"different"`
	Typing         int      `json:"typingCompleted"`
	Assessed       int      `json:"assessed"`
	Accuracy       *float64 `json:"independentAccuracy"`
	LegacyCorrect  int      `json:"legacyCorrect"`
	LegacyAccuracy *float64 `json:"legacyAccuracy"`
	MetricVersion  int      `json:"metricVersion"`
}

// RoundOneDecimal 四舍五入到一位小数（原与指标聚合共用的纯函数，现统一收纳于本包）。
func RoundOneDecimal(value float64) float64 {
	return float64(int(value*10+0.5)) / 10
}

func (m *Metrics) Recalc() {
	m.Assessed = m.Correct + m.Assisted + m.Incorrect + m.Revealed
	m.LegacyCorrect = m.Correct + m.Typing
	m.MetricVersion = 2
	m.Accuracy = nil
	if m.Assessed > 0 {
		v := RoundOneDecimal(100 * float64(m.Correct) / float64(m.Assessed))
		m.Accuracy = &v
	}
	m.LegacyAccuracy = nil
	if m.Answered > 0 {
		v := RoundOneDecimal(100 * float64(m.LegacyCorrect) / float64(m.Answered))
		m.LegacyAccuracy = &v
	}
}

func (m *Metrics) Add(result string) {
	m.Answered++
	switch result {
	case "correct":
		m.Correct++
	case "assisted":
		m.Assisted++
	case "incorrect":
		m.Incorrect++
	case "revealed":
		m.Revealed++
	case "different":
		m.Different++
	case "completed":
		m.Typing++
	}
	m.Recalc()
}

// AddMetrics 将另一份已聚合指标的计数并入自身（用于汇总），随后 Recalc。
func (m *Metrics) AddMetrics(other Metrics) {
	m.Answered += other.Answered
	m.Correct += other.Correct
	m.Assisted += other.Assisted
	m.Incorrect += other.Incorrect
	m.Revealed += other.Revealed
	m.Different += other.Different
	m.Typing += other.Typing
	m.Recalc()
}
