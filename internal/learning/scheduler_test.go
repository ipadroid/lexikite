package learning

import (
	"testing"
	"time"
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestOrderedAttemptsSortsFiltersAndKeepsIndex(t *testing.T) {
	attempts := []ReviewAttempt{
		{ID: "b", CardID: "c", Mode: "translate", CreatedAt: "2026-12-03T08:00:00Z"},
		{ID: "bad", CardID: "c", Mode: "translate", CreatedAt: "not-a-time"},
		{ID: "a", CardID: "c", Mode: "translate", CreatedAt: "2026-12-03T08:00:00Z"},
		{ID: "z", CardID: "c", Mode: "translate", CreatedAt: "2026-12-02T08:00:00Z"},
	}
	got := OrderedAttempts(attempts)
	// (when, ID) 排序：z 最早；b/a 同刻按 ID 升序为 a、b；bad 被过滤。
	wantIDs := []string{"z", "a", "b"}
	wantIndex := []int{3, 2, 0}
	if len(got) != len(wantIDs) {
		t.Fatalf("len=%d，期望 %d（%+v）", len(got), len(wantIDs), got)
	}
	for i := range wantIDs {
		if got[i].Attempt.ID != wantIDs[i] || got[i].Index != wantIndex[i] {
			t.Fatalf("got[%d]=%+v，期望 ID=%s Index=%d", i, got[i], wantIDs[i], wantIndex[i])
		}
	}
}

func TestReviewLocationFallback(t *testing.T) {
	if loc := ReviewLocation("Asia/Shanghai"); loc.String() != "Asia/Shanghai" {
		t.Fatalf("loc=%s", loc)
	}
	if loc := ReviewLocation("Invalid/Timezone"); loc.String() != DefaultReviewTimezone {
		t.Fatalf("非法时区应回退默认，loc=%s", loc)
	}
	if loc := ReviewLocation(""); loc.String() != DefaultReviewTimezone {
		t.Fatalf("空时区应回退默认，loc=%s", loc)
	}
	if d := ReviewDayDifference("2026-12-01", "2026-12-04"); d != 3 {
		t.Fatalf("ReviewDayDifference=%d，期望 3", d)
	}
}

func TestLadderV1TransitionAndFinalize(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	at := func(id, result, created string) ReviewAttempt {
		return ReviewAttempt{ID: id, CardID: "c1", Mode: "translate", Result: result, CreatedAt: created}
	}
	// 独立答对升至 Stage 1，到期 +24h。
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	states := EvaluateLadderV1([]ReviewAttempt{at("a1", "correct", "2026-12-03T08:00:00+08:00")}, loc, now)
	s := states[Pair{"c1", "translate"}]
	if s.Stage != 1 || s.DueDate != "2026-12-04" || !s.IsDueToday || s.MasteryLabel != "待巩固" || s.NextReviewLabel != "今天复习" {
		t.Fatalf("首次答对：%+v", s)
	}
	// 20 小时内再次独立答对不升阶。
	states = EvaluateLadderV1([]ReviewAttempt{
		at("a1", "correct", "2026-12-03T08:00:00+08:00"),
		at("a2", "correct", "2026-12-03T20:00:00+08:00"),
	}, loc, now)
	if s = states[Pair{"c1", "translate"}]; s.Stage != 1 || s.AttemptsCount != 2 {
		t.Fatalf("20h 内再答对应不升阶：%+v", s)
	}
	// 答错清零阶段，DueAt 为 +10 分钟。
	states = EvaluateLadderV1([]ReviewAttempt{
		at("a1", "correct", "2026-12-01T08:00:00+08:00"),
		at("a2", "incorrect", "2026-12-03T08:00:00+08:00"),
	}, loc, now)
	s = states[Pair{"c1", "translate"}]
	wantDue := time.Date(2026, 12, 3, 8, 10, 0, 0, loc)
	if s.Stage != 0 || !s.DueAt.Equal(wantDue) || !s.QualifiedAt.IsZero() || s.MasteryLabel != "学习中" {
		t.Fatalf("答错清零：%+v（wantDue=%s）", s, wantDue)
	}
	// 用提示答错的 Reason 区分（assisted 本身即非 correct 分支）。
	// 逾期：DueDate 早于 today 时 OverdueDays 与 DetailNote 后缀。
	states = EvaluateLadderV1([]ReviewAttempt{at("a1", "correct", "2026-11-29T08:00:00+08:00")}, loc, now)
	s = states[Pair{"c1", "translate"}]
	if s.DueDate != "2026-11-30" || s.OverdueDays != 4 {
		t.Fatalf("逾期计算：%+v", s)
	}
	// 有界重放：超过 now 的作答被截断；无界重放包含。
	future := []ReviewAttempt{at("f1", "correct", "2026-12-05T08:00:00+08:00")}
	if got := ReplayLadderV1Core(future, loc, now, true); len(got) != 0 {
		t.Fatalf("有界重放应截断未来作答：%+v", got)
	}
	if got := ReplayLadderV1Core(future, loc, now, false); len(got) != 1 {
		t.Fatalf("无界重放应包含未来作答：%+v", got)
	}
}

func TestLadderV2TransitionRepresentative(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	at := func(id, result, created string) ReviewAttempt {
		return ReviewAttempt{ID: id, CardID: "c1", Mode: "translate", Result: result, CreatedAt: created}
	}
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	pair := Pair{"c1", "translate"}
	// 首次答对：Stage 1，DueDate 为次日（间隔 1 天）。
	s := EvaluateLadderV2([]ReviewAttempt{at("a1", "correct", "2026-12-03T08:00:00+08:00")}, loc, now)[pair]
	if s.Stage != 1 || s.DueDate != "2026-12-04" || s.NeedsRetry {
		t.Fatalf("首次答对：%+v", s)
	}
	// 同日再答对不重复升阶。
	s = EvaluateLadderV2([]ReviewAttempt{
		at("a1", "correct", "2026-12-03T08:00:00+08:00"),
		at("a2", "correct", "2026-12-03T20:00:00+08:00"),
	}, loc, now)[pair]
	if s.Stage != 1 || s.AttemptsCount != 2 {
		t.Fatalf("同日再答对应不升阶：%+v", s)
	}
	// 错误：Stage 软回退 2、新错误不重复回退（已在 retry 中）、NeedsRetry 与明日到期。
	s = EvaluateLadderV2([]ReviewAttempt{
		at("a1", "correct", "2026-11-30T08:00:00+08:00"), // Stage1, due 12-01
		at("a2", "correct", "2026-12-01T08:00:00+08:00"), // Stage2, due 12-04
		at("a3", "incorrect", "2026-12-04T08:00:00+08:00"),
	}, loc, time.Date(2026, 12, 4, 9, 0, 0, 0, loc))[pair]
	if s.Stage != 0 || !s.NeedsRetry || s.DueDate != "2026-12-04" {
		t.Fatalf("错误软回退（已有更早到期不推远）：%+v", s)
	}
	// assisted 只回退 1。
	s = EvaluateLadderV2([]ReviewAttempt{
		at("a1", "correct", "2026-11-30T08:00:00+08:00"),
		at("a2", "correct", "2026-12-01T08:00:00+08:00"),
		at("a3", "assisted", "2026-12-04T08:00:00+08:00"),
	}, loc, time.Date(2026, 12, 4, 9, 0, 0, 0, loc))[pair]
	if s.Stage != 1 || !s.NeedsRetry {
		t.Fatalf("assisted 回退 1：%+v", s)
	}
	// different 只标记待核对不降阶。
	s = EvaluateLadderV2([]ReviewAttempt{
		at("a1", "correct", "2026-11-30T08:00:00+08:00"),
		at("a2", "different", "2026-12-01T08:00:00+08:00"),
	}, loc, now)[pair]
	if s.Stage != 1 || !s.NeedsReview {
		t.Fatalf("different 只待核对：%+v", s)
	}
	// typing 不产生状态。
	typing := ReviewAttempt{ID: "t1", CardID: "c1", Mode: "typing", Result: "completed", CreatedAt: "2026-12-03T08:00:00+08:00"}
	if got := EvaluateLadderV2([]ReviewAttempt{typing}, loc, now); len(got) != 0 {
		t.Fatalf("typing 应无状态：%+v", got)
	}
	// 短时重试窗口内答对仍保持 NeedsRetry；窗口后答对解除重试但不升阶。
	base := []ReviewAttempt{at("e1", "incorrect", "2026-12-03T08:00:00+08:00")}
	s = EvaluateLadderV2(append(base, at("c1x", "correct", "2026-12-03T08:05:00+08:00")), loc, now)[pair]
	if !s.NeedsRetry {
		t.Fatalf("重试窗口内答对应保持待重试：%+v", s)
	}
	s = EvaluateLadderV2(append(base, at("c1x", "correct", "2026-12-03T08:15:00+08:00")), loc, now)[pair]
	if s.NeedsRetry || s.Stage != 0 || s.DueDate != "2026-12-04" {
		t.Fatalf("窗口后答对解除重试不升阶：%+v", s)
	}
}

func TestDiffReviewStatesCounts(t *testing.T) {
	retryAt, _ := time.Parse(time.RFC3339Nano, "2026-12-04T08:10:00+08:00")
	retryAtOtherTZ, _ := time.Parse(time.RFC3339Nano, "2026-12-04T00:10:00Z")
	base := map[Pair]CardState{
		{"same", "translate"}:       {Stage: 1, DueDate: "2026-12-04"},
		{"stage-due", "translate"}:  {Stage: 2, DueDate: "2026-12-05"},
		{"retry", "translate"}:      {Stage: 0, DueDate: "2026-12-03"},
		{"retry-same", "translate"}: {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"retry-time", "translate"}: {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"only-base", "translate"}:  {Stage: 3, DueDate: "2026-12-10"},
	}
	shadow := map[Pair]CardState{
		{"same", "translate"}:        {Stage: 1, DueDate: "2026-12-04"},
		{"stage-due", "translate"}:   {Stage: 1, DueDate: "2026-12-04"},
		{"retry", "translate"}:       {Stage: 0, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"retry-same", "translate"}:  {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAtOtherTZ},
		{"retry-time", "translate"}:  {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt.Add(time.Hour)},
		{"only-shadow", "translate"}: {Stage: 1, DueDate: "2026-12-06", NeedsRetry: true, RetryAt: retryAt},
	}
	want := ShadowDiff{
		TotalPairs:          7,
		StageDiffPairs:      1,
		DueDateDiffPairs:    2,
		NeedsRetryDiffPairs: 1,
		RetryAtDiffPairs:    2,
		PairSetDiffPairs:    2,
		// 分桶（只增）：stage-due 为降阶且 due 提前 1 天；retry 为 due 延后 1 天且仅 shadow 待重试。
		StageDownPairs:            1,
		DueEarlierPairs:           1,
		DueLaterPairs:             1,
		DueMaxAbsDaysDiff:         1,
		NeedsRetryOnlyShadowPairs: 1,
		PairSetOnlyBasePairs:      1,
		PairSetOnlyShadowPairs:    1,
	}
	if got := DiffReviewStates(base, shadow); got != want {
		t.Fatalf("DiffReviewStates=%+v，期望 %+v", got, want)
	}
	if got := DiffReviewStates(nil, nil); got != (ShadowDiff{}) {
		t.Fatalf("空状态差异应为零，得到 %+v", got)
	}
}

func TestDiffReviewStatesBuckets(t *testing.T) {
	p := func(card string) Pair { return Pair{CardID: card, Mode: "translate"} }
	cases := []struct {
		name   string
		base   map[Pair]CardState
		shadow map[Pair]CardState
		want   ShadowDiff
	}{
		{name: "空map", base: nil, shadow: nil, want: ShadowDiff{}},
		{
			name:   "完全相同含相同不可解析DueDate不计差异",
			base:   map[Pair]CardState{p("a"): {Stage: 1, DueDate: "bogus", NeedsRetry: true}},
			shadow: map[Pair]CardState{p("a"): {Stage: 1, DueDate: "bogus", NeedsRetry: true}},
			want:   ShadowDiff{TotalPairs: 1},
		},
		{
			name:   "stage升",
			base:   map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-04"}},
			shadow: map[Pair]CardState{p("a"): {Stage: 3, DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, StageDiffPairs: 1, StageUpPairs: 1},
		},
		{
			name:   "stage降",
			base:   map[Pair]CardState{p("a"): {Stage: 3, DueDate: "2026-12-04"}},
			shadow: map[Pair]CardState{p("a"): {Stage: 0, DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, StageDiffPairs: 1, StageDownPairs: 1},
		},
		{
			name:   "due提前",
			base:   map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-10"}},
			shadow: map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, DueDateDiffPairs: 1, DueEarlierPairs: 1, DueMaxAbsDaysDiff: 6},
		},
		{
			name:   "due延后",
			base:   map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-04"}},
			shadow: map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-11"}},
			want:   ShadowDiff{TotalPairs: 1, DueDateDiffPairs: 1, DueLaterPairs: 1, DueMaxAbsDaysDiff: 7},
		},
		{
			name:   "due相同不计方向与幅度",
			base:   map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-04"}},
			shadow: map[Pair]CardState{p("a"): {Stage: 1, DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1},
		},
		{
			name: "due幅度取最大值",
			base: map[Pair]CardState{
				p("a"): {DueDate: "2026-12-06"},
				p("b"): {DueDate: "2026-12-04"},
			},
			shadow: map[Pair]CardState{
				p("a"): {DueDate: "2026-12-04"}, // 提前 2 天
				p("b"): {DueDate: "2026-12-13"}, // 延后 9 天
			},
			want: ShadowDiff{TotalPairs: 2, DueDateDiffPairs: 2, DueEarlierPairs: 1, DueLaterPairs: 1, DueMaxAbsDaysDiff: 9},
		},
		{
			name:   "needsRetry仅shadow",
			base:   map[Pair]CardState{p("a"): {DueDate: "2026-12-04"}},
			shadow: map[Pair]CardState{p("a"): {DueDate: "2026-12-04", NeedsRetry: true}},
			want:   ShadowDiff{TotalPairs: 1, NeedsRetryDiffPairs: 1, NeedsRetryOnlyShadowPairs: 1},
		},
		{
			name:   "needsRetry仅base",
			base:   map[Pair]CardState{p("a"): {DueDate: "2026-12-04", NeedsRetry: true}},
			shadow: map[Pair]CardState{p("a"): {DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, NeedsRetryDiffPairs: 1, NeedsRetryOnlyBasePairs: 1},
		},
		{
			name:   "due解析失败一侧空",
			base:   map[Pair]CardState{p("a"): {DueDate: ""}},
			shadow: map[Pair]CardState{p("a"): {DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, DueDateDiffPairs: 1, DueDateUnparseablePairs: 1},
		},
		{
			name:   "due解析失败一侧非法字符串",
			base:   map[Pair]CardState{p("a"): {DueDate: "bogus"}},
			shadow: map[Pair]CardState{p("a"): {DueDate: "2026-12-04"}},
			want:   ShadowDiff{TotalPairs: 1, DueDateDiffPairs: 1, DueDateUnparseablePairs: 1},
		},
		{
			name:   "due解析失败两侧均非法但字符串不同",
			base:   map[Pair]CardState{p("a"): {DueDate: "bogus-a"}},
			shadow: map[Pair]CardState{p("a"): {DueDate: "bogus-b"}},
			want:   ShadowDiff{TotalPairs: 1, DueDateDiffPairs: 1, DueDateUnparseablePairs: 1},
		},
		{
			name:   "单边pair不计任何方向分桶",
			base:   map[Pair]CardState{p("only-base"): {Stage: 5, DueDate: "2026-12-01", NeedsRetry: true}},
			shadow: map[Pair]CardState{p("only-shadow"): {Stage: 0, DueDate: "2026-12-20"}},
			want:   ShadowDiff{TotalPairs: 2, PairSetDiffPairs: 2, PairSetOnlyBasePairs: 1, PairSetOnlyShadowPairs: 1},
		},
		{
			name:   "单边仅base的typing结构性差异",
			base:   map[Pair]CardState{{CardID: "t", Mode: "typing"}: {Stage: 0, DueDate: "2026-12-04", LastResult: "completed"}},
			shadow: map[Pair]CardState{},
			want:   ShadowDiff{TotalPairs: 1, PairSetDiffPairs: 1, PairSetOnlyBasePairs: 1, PairSetOnlyBaseTypingPairs: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DiffReviewStates(tc.base, tc.shadow)
			if got != tc.want {
				t.Fatalf("DiffReviewStates=%+v，期望 %+v", got, tc.want)
			}
			// 不变式：方向分桶之和应还原既有总数（解析成功且天数差非零的规范日期口径下）。
			if got.StageUpPairs+got.StageDownPairs != got.StageDiffPairs {
				t.Fatalf("stage 分桶之和≠StageDiffPairs：%+v", got)
			}
			if got.NeedsRetryOnlyShadowPairs+got.NeedsRetryOnlyBasePairs != got.NeedsRetryDiffPairs {
				t.Fatalf("needsRetry 分桶之和≠NeedsRetryDiffPairs：%+v", got)
			}
			if got.DueEarlierPairs+got.DueLaterPairs+got.DueDateUnparseablePairs != got.DueDateDiffPairs {
				t.Fatalf("due 分桶之和≠DueDateDiffPairs：%+v", got)
			}
			if got.PairSetOnlyBasePairs+got.PairSetOnlyShadowPairs != got.PairSetDiffPairs {
				t.Fatalf("pair_set 分桶之和≠PairSetDiffPairs：%+v", got)
			}
			if got.PairSetOnlyBaseTypingPairs > got.PairSetOnlyBasePairs {
				t.Fatalf("typing 子集不应超过仅 base 总数：%+v", got)
			}
		})
	}
}
