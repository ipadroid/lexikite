package main

import "wordcard/internal/learning"

// learningMetrics 统一统计口径（metricVersion=2）：
// 客观正确率分母 assessed = correct+assisted+incorrect+revealed；
// different（待核对）与 typing(completed) 不入分母、不推进掌握。
// 分母为 0 时 independentAccuracy 为 nil（JSON null），不显示 0/100。
// LegacyCorrect/LegacyAccuracy 保留旧口径（completed 计为正确、分母为全部已答）并存一版。
//
// 实现已迁入 internal/learning.Metrics；此处以同布局定义类型保留基线字段、JSON tag、
// 复合字面量与未导出方法名（add/addMetrics/recalc），使既有调用点逐字不变。
// 未用类型别名的原因：别名无法从本包引用 learning 中未导出的名字，
// 而既有调用点使用 .add/.recalc/.addMetrics；改用定义类型 + 本地委托方法，
// 每次委托只做一次结构体拷贝（12 个字段），无语义差异。
type learningMetrics learning.Metrics

func (m *learningMetrics) recalc() {
	snapshot := learning.Metrics(*m)
	snapshot.Recalc()
	*m = learningMetrics(snapshot)
}

func (m *learningMetrics) add(result string) {
	snapshot := learning.Metrics(*m)
	snapshot.Add(result)
	*m = learningMetrics(snapshot)
}

// addMetrics 将另一份已聚合指标的计数并入自身（用于汇总），随后 recalc。
func (m *learningMetrics) addMetrics(other learningMetrics) {
	snapshot := learning.Metrics(*m)
	snapshot.AddMetrics(learning.Metrics(other))
	*m = learningMetrics(snapshot)
}

// roundOneDecimal 纯函数实现已迁入 internal/learning，本处仅作同名包装供既有调用点复用，
// 保证全仓只有一份实现。
func roundOneDecimal(value float64) float64 {
	return learning.RoundOneDecimal(value)
}
