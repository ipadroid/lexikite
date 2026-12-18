package learning

import "time"

// ShadowDiff 是两组状态的聚合差异计数（纯函数产物）。
type ShadowDiff struct {
	TotalPairs          int // 两组状态 pair 并集大小（评估覆盖的 pair 总数）
	StageDiffPairs      int // 两边都存在且 Stage 不同的 pair 数
	DueDateDiffPairs    int // 两边都存在且 DueDate（字符串）不同的 pair 数
	NeedsRetryDiffPairs int // 两边都存在且 NeedsRetry 不同的 pair 数
	RetryAtDiffPairs    int // 两边都存在且 RetryAt 时刻不同（time.Equal 口径）的 pair 数
	// PairSetDiffPairs：只在一边存在的 pair 数（对称差集，如 V2 不产生 typing 状态）。
	// 单边存在的 pair 只计此项，不重复计入上面各字段差异。
	PairSetDiffPairs int

	// 以下为聚合分桶（只增不改既有字段口径）：仅对两边都存在的 pair 比较的分桶
	// 之和分别还原 Stage/DueDate/NeedsRetry 差异总数；单边 pair 只计 PairSet 分桶。
	StageUpPairs   int // Stage 不同且 shadow.Stage > base.Stage（V2 升阶更高）的 pair 数
	StageDownPairs int // Stage 不同且 shadow.Stage < base.Stage（V2 升阶更低）的 pair 数
	// DueEarlierPairs/DueLaterPairs 以 DueDate 按 DateFormat 解析后的天数差
	// （shadow-base）定方向：负为提前、正为延后。DueDate 字符串不同但任一边
	// 解析失败（含空字符串）时计 DueDateUnparseablePairs，不计方向与幅度。
	DueEarlierPairs         int
	DueLaterPairs           int
	DueDateUnparseablePairs int
	// DueMaxAbsDaysDiff：两边都存在、DueDate 不同且均可解析时，天数差绝对值的最大值；无此类 pair 时为 0。
	DueMaxAbsDaysDiff          int
	NeedsRetryOnlyShadowPairs  int // NeedsRetry 不同且仅 shadow 为 true 的 pair 数
	NeedsRetryOnlyBasePairs    int // NeedsRetry 不同且仅 base 为 true 的 pair 数
	PairSetOnlyBasePairs       int // 仅 base 存在的 pair 数
	PairSetOnlyShadowPairs     int // 仅 shadow 存在的 pair 数
	PairSetOnlyBaseTypingPairs int // 仅 base 且 Pair.Mode=="typing" 的 pair 数（V2 不产生 typing 状态的结构性子集）
}

// DiffReviewStates 计算 base 与 shadow 两组状态的聚合差异（纯函数，不修改入参）。
// 口径：TotalPairs 为并集；Stage/DueDate/NeedsRetry/RetryAt 仅对两边都存在的 pair 比较；
// RetryAt 用 Equal 比较时刻（同一时刻不同时区表示视为相等，零值与零值相等）。
// 分桶：Stage 按 shadow-base 方向分升/降；DueDate 先按字符串判差异，再以 DateFormat
// 解析两边计算天数差分提前/延后并取绝对值最大值，任一边不可解析（含空）单独计
// DueDateUnparseablePairs（规范 DueDate 由 Format(DateFormat) 产生，解析成功且
// 天数差为零而字符串不同仅限非规范写法，不计方向与幅度）；NeedsRetry 按单边方向分桶；
// 单边 pair 只计 PairSetOnlyBase/PairSetOnlyShadow，其中仅 base 的 typing 再计子集。
func DiffReviewStates(base, shadow map[Pair]CardState) ShadowDiff {
	var diff ShadowDiff
	both := 0
	for pair, b := range base {
		s, ok := shadow[pair]
		if !ok {
			diff.PairSetDiffPairs++
			diff.PairSetOnlyBasePairs++
			if pair.Mode == "typing" {
				diff.PairSetOnlyBaseTypingPairs++
			}
			continue
		}
		both++
		if b.Stage != s.Stage {
			diff.StageDiffPairs++
			if s.Stage > b.Stage {
				diff.StageUpPairs++
			} else {
				diff.StageDownPairs++
			}
		}
		if b.DueDate != s.DueDate {
			diff.DueDateDiffPairs++
			baseDate, baseErr := time.Parse(DateFormat, b.DueDate)
			shadowDate, shadowErr := time.Parse(DateFormat, s.DueDate)
			if baseErr != nil || shadowErr != nil {
				diff.DueDateUnparseablePairs++
			} else {
				days := int(shadowDate.Sub(baseDate) / (24 * time.Hour))
				if days < 0 {
					diff.DueEarlierPairs++
					if -days > diff.DueMaxAbsDaysDiff {
						diff.DueMaxAbsDaysDiff = -days
					}
				} else if days > 0 {
					diff.DueLaterPairs++
					if days > diff.DueMaxAbsDaysDiff {
						diff.DueMaxAbsDaysDiff = days
					}
				}
			}
		}
		if b.NeedsRetry != s.NeedsRetry {
			diff.NeedsRetryDiffPairs++
			if s.NeedsRetry {
				diff.NeedsRetryOnlyShadowPairs++
			} else {
				diff.NeedsRetryOnlyBasePairs++
			}
		}
		if !b.RetryAt.Equal(s.RetryAt) {
			diff.RetryAtDiffPairs++
		}
	}
	for pair := range shadow {
		if _, ok := base[pair]; !ok {
			diff.PairSetDiffPairs++
			diff.PairSetOnlyShadowPairs++
		}
	}
	diff.TotalPairs = len(base) + len(shadow) - both
	return diff
}
