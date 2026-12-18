package main

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

// captureShadowLogs 将 slog 默认 logger 指向缓冲，供影子日志断言；测试结束恢复。
func captureShadowLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestDiffReviewStatesCounts(t *testing.T) {
	retryAt, _ := time.Parse(time.RFC3339Nano, "2026-12-04T08:10:00+08:00")
	// 同一时刻的不同时区表示应视为相等（time.Equal 口径）。
	retryAtOtherTZ, _ := time.Parse(time.RFC3339Nano, "2026-12-04T00:10:00Z")
	base := map[practicePair]ReviewCardState{
		{"same", "translate"}:       {Stage: 1, DueDate: "2026-12-04"},
		{"stage-due", "translate"}:  {Stage: 2, DueDate: "2026-12-05"},
		{"retry", "translate"}:      {Stage: 0, DueDate: "2026-12-03"},
		{"retry-same", "translate"}: {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"retry-time", "translate"}: {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"only-base", "translate"}:  {Stage: 3, DueDate: "2026-12-10"},
	}
	shadow := map[practicePair]ReviewCardState{
		{"same", "translate"}:        {Stage: 1, DueDate: "2026-12-04"},
		{"stage-due", "translate"}:   {Stage: 1, DueDate: "2026-12-04"},
		{"retry", "translate"}:       {Stage: 0, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt},
		{"retry-same", "translate"}:  {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAtOtherTZ},
		{"retry-time", "translate"}:  {Stage: 1, DueDate: "2026-12-04", NeedsRetry: true, RetryAt: retryAt.Add(time.Hour)},
		{"only-shadow", "translate"}: {Stage: 1, DueDate: "2026-12-06", NeedsRetry: true, RetryAt: retryAt},
	}
	// 口径：total 为两集合并集；stage/dueDate/needsRetry/retryAt 只对两边都存在的 pair 比较；
	// 单边存在的 pair 只计 pairSetDiff，不重复计入各字段差异；retryAt 用 Equal 比较时刻。
	want := reviewShadowDiff{
		TotalPairs:          7,
		StageDiffPairs:      1,
		DueDateDiffPairs:    2,
		NeedsRetryDiffPairs: 1,
		RetryAtDiffPairs:    2, // retry（零值 vs 非零）与 retry-time（时刻不同）；retry-same 时刻相等不计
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
	if got := diffReviewStates(base, shadow); got != want {
		t.Fatalf("diffReviewStates=%+v，期望 %+v", got, want)
	}
	if got := diffReviewStates(nil, nil); got != (reviewShadowDiff{}) {
		t.Fatalf("空状态差异应为零，得到 %+v", got)
	}
}

func TestReviewShadowEnabledAndSchedulerFromEnv(t *testing.T) {
	for env, want := range map[string]bool{
		"ladder_v2_shadow":   true,
		" ladder_v2_shadow ": true,
		"":                   false,
		"ladder_v1":          false,
		"ladder_v2":          false,
		"something-else":     false,
		"LADDER_V2_SHADOW":   false,
	} {
		t.Setenv("WORDY_REVIEW_SCHEDULER", env)
		if got := reviewShadowEnabled(); got != want {
			t.Fatalf("env=%q reviewShadowEnabled=%v，期望 %v", env, got, want)
		}
	}
	// 未知值（含 shadow 字符串经 schedulerFor）仍回退 ladder_v1，安全默认不变。
	if got := schedulerFor("ladder_v2_shadow").Version(); got != "ladder_v1" {
		t.Fatalf("schedulerFor(ladder_v2_shadow)=%q，期望 ladder_v1", got)
	}
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2_shadow")
	if got := schedulerFromEnv().Version(); got != "ladder_v1" {
		t.Fatalf("shadow 时 schedulerFromEnv 版本=%q，期望对外仍为 ladder_v1（计划持久化版本不变）", got)
	}
}

func TestReviewShadowSchedulerEvaluateMatchesV1AndLogs(t *testing.T) {
	buf := captureShadowLogs(t)
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2_shadow")
	loc := reviewLocation(defaultReviewTimezone)
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	attempts := []Attempt{
		{ID: "a1", CardID: "duecard", Mode: "translate", Result: "correct", CreatedAt: "2026-12-03T08:00:00+08:00"},
		{ID: "a2", CardID: "retrycard", Mode: "translate", Result: "incorrect", CreatedAt: "2026-12-03T08:00:00+08:00"},
	}
	want := ladderV1{}.Evaluate(attempts, loc, now)
	got := schedulerFromEnv().Evaluate(attempts, loc, now)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("影子包装 Evaluate 应与 ladder_v1 逐项一致：\n got=%+v\nwant=%+v", got, want)
	}
	log := buf.String()
	for _, field := range []string{`"msg":"review_scheduler_shadow_diff"`, `"stage_diff_pairs":0`, `"due_date_diff_pairs":1`, `"needs_retry_diff_pairs":1`, `"pair_total":2`,
		// 新增分桶：retrycard 仅 shadow 待重试且 due 延后 1 天；duecard 无差异；无升降阶/单边/不可解析。
		`"stage_up_pairs":0`, `"stage_down_pairs":0`, `"due_earlier_pairs":0`, `"due_later_pairs":1`, `"due_date_unparseable_pairs":0`, `"due_max_abs_days_diff":1`,
		`"needs_retry_only_shadow_pairs":1`, `"needs_retry_only_base_pairs":0`, `"pair_set_only_base_pairs":0`, `"pair_set_only_shadow_pairs":0`, `"pair_set_only_base_typing_pairs":0`} {
		if !strings.Contains(log, field) {
			t.Fatalf("影子日志缺少 %s，日志=%s", field, log)
		}
	}
	for _, leak := range []string{"duecard", "retrycard", "incorrect", "correct"} {
		if strings.Contains(log, leak) {
			t.Fatalf("影子日志不应包含敏感内容 %q，日志=%s", leak, log)
		}
	}
}

func TestReviewShadowPanicDoesNotAffectMainResult(t *testing.T) {
	buf := captureShadowLogs(t)
	loc := reviewLocation(defaultReviewTimezone)
	now := time.Date(2026, 12, 4, 7, 0, 0, 0, loc)
	base := map[practicePair]ReviewCardState{{"c", "translate"}: {Stage: 1, DueDate: "2026-12-04"}}
	// 影子评估 panic 时只记失败日志、不向上抛（本函数若 panic 测试即失败）。
	emitReviewShadowDiffWithEvaluator(base, nil, loc, now, func([]Attempt, *time.Location, time.Time) map[practicePair]ReviewCardState {
		panic("boom")
	})
	if log := buf.String(); !strings.Contains(log, "review_scheduler_shadow_failed") {
		t.Fatalf("panic 应记录失败日志，日志=%s", log)
	}
}

// buildShadowFixture 以固定数据构造两套环境口径一致的 review fixture。
func buildShadowFixture(t *testing.T) *reviewFixture {
	t.Helper()
	f := newReviewFixture(t)
	f.card("duecard")
	f.card("retrycard")
	yesterday := time.Date(2026, 12, 3, 8, 0, 0, 0, f.now.Location())
	f.attempt("due-1", "duecard", "translate", "correct", "child", yesterday)
	f.attempt("retry-1", "retrycard", "translate", "incorrect", "child", yesterday)
	return f
}

func TestReviewShadowModeTodayProgressIdenticalToV1(t *testing.T) {
	// 基线：env 未设置（ladder_v1），记录 today/progress 响应与持久化版本。
	t.Setenv("WORDY_REVIEW_SCHEDULER", "")
	baseF := buildShadowFixture(t)
	baseToday := baseF.today()
	var baseProgress reviewProgressResponse
	baseF.request("GET", "/api/review/progress?collectionId=all", "", 200, &baseProgress)
	var baseVersion string
	if err := baseF.s.QueryRow(`SELECT scheduler_version FROM daily_review_plans WHERE owner_id='family' AND learner_id='child' AND plan_date='2026-12-04'`).Scan(&baseVersion); err != nil {
		t.Fatal(err)
	}
	if baseVersion != "ladder_v1" || baseToday.SchedulerVersion != "ladder_v1" {
		t.Fatalf("基线版本异常：db=%q resp=%q", baseVersion, baseToday.SchedulerVersion)
	}

	// 影子模式：对外响应须与 v1 完全一致，计划版本仍为 ladder_v1，且产生聚合日志。
	buf := captureShadowLogs(t)
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2_shadow")
	f := buildShadowFixture(t)
	shadowToday := f.today()
	var shadowProgress reviewProgressResponse
	f.request("GET", "/api/review/progress?collectionId=all", "", 200, &shadowProgress)
	if !reflect.DeepEqual(shadowToday, baseToday) {
		t.Fatalf("shadow today 与 v1 不一致：\n got=%+v\nwant=%+v", shadowToday, baseToday)
	}
	if !reflect.DeepEqual(shadowProgress, baseProgress) {
		t.Fatalf("shadow progress 与 v1 不一致：\n got=%+v\nwant=%+v", shadowProgress, baseProgress)
	}
	var version string
	if err := f.s.QueryRow(`SELECT scheduler_version FROM daily_review_plans WHERE owner_id='family' AND learner_id='child' AND plan_date='2026-12-04'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != "ladder_v1" {
		t.Fatalf("daily_review_plans.scheduler_version=%q，期望仍为 ladder_v1（影子不得写计划版本）", version)
	}
	log := buf.String()
	if strings.Count(log, "review_scheduler_shadow_diff") < 2 {
		t.Fatalf("today 与 progress 各应有一次影子聚合日志，日志=%s", log)
	}
	for _, field := range []string{`"due_date_diff_pairs":1`, `"needs_retry_diff_pairs":1`, `"stage_diff_pairs":0`, `"pair_total":2`,
		`"stage_up_pairs":0`, `"stage_down_pairs":0`, `"due_earlier_pairs":0`, `"due_later_pairs":1`, `"due_date_unparseable_pairs":0`, `"due_max_abs_days_diff":1`,
		`"needs_retry_only_shadow_pairs":1`, `"needs_retry_only_base_pairs":0`, `"pair_set_only_base_pairs":0`, `"pair_set_only_shadow_pairs":0`, `"pair_set_only_base_typing_pairs":0`} {
		if !strings.Contains(log, field) {
			t.Fatalf("影子日志缺少 %s，日志=%s", field, log)
		}
	}
	// 聚合日志禁含卡片 ID、答案内容与孩子姓名（fixture 中孩子名为“甲”，卡面含 apple/苹果）。
	for _, leak := range []string{"duecard", "retrycard", "apple", "苹果", "甲"} {
		if strings.Contains(log, leak) {
			t.Fatalf("影子日志包含敏感内容 %q，日志=%s", leak, log)
		}
	}
	// 当日计划已冻结为 v1 后再次请求仍走冻结版本且继续打影子日志（不得被持久化逻辑绕过）。
	buf.Reset()
	again := f.today()
	if again.SchedulerVersion != "ladder_v1" {
		t.Fatalf("冻结后版本=%q，期望 ladder_v1", again.SchedulerVersion)
	}
	if !strings.Contains(buf.String(), "review_scheduler_shadow_diff") {
		t.Fatalf("已有计划的后续请求应继续产生影子日志，日志=%s", buf.String())
	}
}

func TestReviewShadowDisabledNoLogWhenEnvUnsetOrUnknown(t *testing.T) {
	for _, env := range []string{"", "something-else", "ladder_v2"} {
		t.Run("env="+env, func(t *testing.T) {
			buf := captureShadowLogs(t)
			t.Setenv("WORDY_REVIEW_SCHEDULER", env)
			f := buildShadowFixture(t)
			today := f.today()
			wantVersion := "ladder_v1"
			if env == "ladder_v2" {
				wantVersion = "ladder_v2"
			}
			if today.SchedulerVersion != wantVersion {
				t.Fatalf("env=%q schedulerVersion=%q，期望 %q", env, today.SchedulerVersion, wantVersion)
			}
			if strings.Contains(buf.String(), "review_scheduler_shadow") {
				t.Fatalf("env=%q 不应产生影子日志，日志=%s", env, buf.String())
			}
		})
	}
}

// 组卷（practiceCandidates 经 schedulerFromEnv().Evaluate）影子模式：候选结果与 v1 一致且有聚合日志。
func TestReviewShadowCoversPracticeCandidatesDue(t *testing.T) {
	buf := captureShadowLogs(t)
	f := newReviewFixture(t)
	f.card("dueonly")
	// practiceCandidates 用真实 time.Now()，以相对真实时间的作答构造确定到期。
	f.attempt("due-real", "dueonly", "translate", "correct", "child", time.Now().Add(-48*time.Hour))
	config := practiceConfig{CollectionID: "all", Scope: "due", Counts: map[string]int{"translate": 1}}

	run := func() []string {
		tx, err := f.s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		_, _, candidates, err := practiceCandidates(tx, f.user.ID, config, "child")
		if err != nil {
			t.Fatal(err)
		}
		return candidates["translate"]
	}

	t.Setenv("WORDY_REVIEW_SCHEDULER", "")
	baseCandidates := run()
	buf.Reset()
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2_shadow")
	shadowCandidates := run()
	if !reflect.DeepEqual(shadowCandidates, baseCandidates) {
		t.Fatalf("组卷 due 候选在 shadow 下改变：got=%v want=%v", shadowCandidates, baseCandidates)
	}
	if len(baseCandidates) != 1 {
		t.Fatalf("确定性护栏：due 候选应为 1，得到 %v", baseCandidates)
	}
	if !strings.Contains(buf.String(), "review_scheduler_shadow_diff") {
		t.Fatalf("组卷调度评估应产生影子日志，日志=%s", buf.String())
	}
}
