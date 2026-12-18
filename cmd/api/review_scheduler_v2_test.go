package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

type srsV2FixtureAttempt struct {
	ID        string `json:"id"`
	CardID    string `json:"cardId"`
	Mode      string `json:"mode"`
	Result    string `json:"result"`
	Hint      bool   `json:"hint"`
	Revealed  bool   `json:"revealed"`
	CreatedAt string `json:"createdAt"`
}

type srsV2FixtureExpected struct {
	CardID      string `json:"cardId"`
	Mode        string `json:"mode"`
	Absent      bool   `json:"absent"`
	Stage       int    `json:"stage"`
	DueDate     string `json:"dueDate"`
	NeedsRetry  bool   `json:"needsRetry"`
	NeedsReview bool   `json:"needsReview"`
	RetryAt     string `json:"retryAt"`
}

type srsV2FixtureCase struct {
	Name     string                `json:"name"`
	Timezone string                `json:"timezone"`
	Now      string                `json:"now"`
	Attempts []srsV2FixtureAttempt `json:"attempts"`
	Expected srsV2FixtureExpected  `json:"expected"`
}

// TestLadderV2Fixtures 以 testdata/srs-v2.json 共用 fixtures 驱动 ladder_v2 状态机。
func TestLadderV2Fixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/srs-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []srsV2FixtureCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("fixtures 为空")
	}
	// 覆盖矩阵的数量护栏：新增案例时同步更新期望维度清单。
	required := map[string]bool{
		"evening-correct-advances-next-morning":                false,
		"stage2-early-correct-inside-interval-no-advance":      false,
		"same-day-consecutive-correct-no-double-advance":       false,
		"stage4-error-drops-2-not-0":                           false,
		"error-then-correct-30s-still-needs-retry":             false,
		"correct-after-retry-window-clears-but-no-advance":     false,
		"non-stage0-also-cools-down-early-correct-keeps-retry": false,
		"different-no-drop-stage-only-needs-review":            false,
		"typing-produces-no-state":                             false,
		"dst-spring-forward-natural-days":                      false,
		"dst-fall-back-natural-days":                           false,
		"future-event-ignored":                                 false,
		"unordered-input-sorted-by-created-at-then-id":         false,
		"assisted-drops-1-not-2":                               false,
		"repeated-error-in-same-retry-period-no-second-drop":   false,
	}
	for _, tc := range cases {
		if _, ok := required[tc.Name]; ok {
			required[tc.Name] = true
		}
		t.Run(tc.Name, func(t *testing.T) {
			loc := reviewLocation(tc.Timezone)
			now, err := time.Parse(time.RFC3339Nano, tc.Now)
			if err != nil {
				t.Fatal(err)
			}
			attempts := make([]Attempt, 0, len(tc.Attempts))
			for _, a := range tc.Attempts {
				attempts = append(attempts, Attempt{
					ID: a.ID, CardID: a.CardID, Mode: a.Mode, Result: a.Result,
					Hint: a.Hint, Revealed: a.Revealed, CreatedAt: a.CreatedAt,
				})
			}
			states := ladderV2{}.Evaluate(attempts, loc, now)
			pair := practicePair{tc.Expected.CardID, tc.Expected.Mode}
			state, ok := states[pair]
			if tc.Expected.Absent {
				if ok {
					t.Fatalf("期望无状态，得到 %+v", state)
				}
				if len(states) != 0 {
					t.Fatalf("期望状态表为空，得到 %+v", states)
				}
				return
			}
			if !ok {
				t.Fatalf("缺少状态 %+v", pair)
			}
			exp := tc.Expected
			if state.Stage != exp.Stage || state.DueDate != exp.DueDate ||
				state.NeedsRetry != exp.NeedsRetry || state.NeedsReview != exp.NeedsReview {
				t.Fatalf("stage=%d dueDate=%q needsRetry=%v needsReview=%v，期望 stage=%d dueDate=%q needsRetry=%v needsReview=%v（state=%+v）",
					state.Stage, state.DueDate, state.NeedsRetry, state.NeedsReview,
					exp.Stage, exp.DueDate, exp.NeedsRetry, exp.NeedsReview, state)
			}
			if exp.RetryAt != "" {
				want, err := time.Parse(time.RFC3339Nano, exp.RetryAt)
				if err != nil {
					t.Fatal(err)
				}
				if !state.RetryAt.Equal(want) {
					t.Fatalf("retryAt=%s，期望 %s", state.RetryAt.Format(time.RFC3339Nano), exp.RetryAt)
				}
			}
		})
	}
	for name, seen := range required {
		if !seen {
			t.Errorf("fixtures 缺少矩阵案例 %q", name)
		}
	}
}

func TestSchedulerForSelectionAndEnvDefault(t *testing.T) {
	if got := schedulerFor("ladder_v2").Version(); got != "ladder_v2" {
		t.Fatalf("schedulerFor(ladder_v2)=%q", got)
	}
	for _, v := range []string{"ladder_v1", "", "unknown", "LADDER_V2"} {
		if got := schedulerFor(v).Version(); got != "ladder_v1" {
			t.Fatalf("schedulerFor(%q)=%q，期望默认 ladder_v1", v, got)
		}
	}
	t.Setenv("WORDY_REVIEW_SCHEDULER", "")
	if got := schedulerFromEnv().Version(); got != "ladder_v1" {
		t.Fatalf("环境变量为空时=%q，期望默认关（ladder_v1）", got)
	}
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2")
	if got := schedulerFromEnv().Version(); got != "ladder_v2" {
		t.Fatalf("显式开启时=%q，期望 ladder_v2", got)
	}
	t.Setenv("WORDY_REVIEW_SCHEDULER", "something-else")
	if got := schedulerFromEnv().Version(); got != "ladder_v1" {
		t.Fatalf("未知取值时=%q，期望回退 ladder_v1", got)
	}
}

// 开关开启后：短时重试项不进入普通今日计划，只出现在 shortTermRetries 中单独呈现。
func TestReviewV2PlanExcludesNeedsRetryButListsShortTermRetry(t *testing.T) {
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2")
	f := newReviewFixture(t)
	f.card("duecard")
	f.card("retrycard")
	// fixture now 为 2026-12-04 07:00（Asia/Shanghai）；以下作答均在昨天。
	yesterday := time.Date(2026, 12, 3, 8, 0, 0, 0, f.now.Location())
	f.attempt("due-1", "duecard", "translate", "correct", "child", yesterday)
	f.attempt("retry-1", "retrycard", "translate", "incorrect", "child", yesterday)

	result := f.today()
	if result.SchedulerVersion != "ladder_v2" {
		t.Fatalf("schedulerVersion=%q，期望 ladder_v2（%+v）", result.SchedulerVersion, result)
	}
	if len(result.Items) != 1 || result.Items[0].CardID != "duecard" {
		t.Fatalf("今日计划应只含长期到期项 duecard，得到 %+v", result.Items)
	}
	found := false
	for _, retry := range result.ShortTermRetries {
		if retry.Card.ID == "retrycard" {
			found = true
			if !retry.IsReady {
				t.Fatalf("昨日错误的短时重试到今日应已就绪：%+v", retry)
			}
		}
	}
	if !found {
		t.Fatalf("shortTermRetries 应单独包含 retrycard，得到 %+v", result.ShortTermRetries)
	}

	var progress reviewProgressResponse
	f.request("GET", "/api/review/progress?collectionId=all", "", 200, &progress)
	if progress.SchedulerVersion != "ladder_v2" {
		t.Fatalf("progress schedulerVersion=%q，期望 ladder_v2", progress.SchedulerVersion)
	}
	for _, item := range progress.Items {
		for _, entry := range item.Modes {
			if item.CardID == "retrycard" && entry.Mode == "translate" {
				if !entry.NeedsRetry || entry.RetryAt == "" {
					t.Fatalf("progress 应显式呈现 needsRetry/retryAt：%+v", entry)
				}
			}
			if item.CardID == "duecard" && entry.Mode == "translate" && entry.NeedsRetry {
				t.Fatalf("到期项不应标记 needsRetry：%+v", entry)
			}
		}
	}
}

// 当日已生成计划以其持久化版本为准：中午开启 V2 不应改写当天计划版本。
func TestReviewPlanFrozenSchedulerVersion(t *testing.T) {
	t.Setenv("WORDY_REVIEW_SCHEDULER", "")
	f := newReviewFixture(t)
	f.card("only")
	yesterday := time.Date(2026, 12, 3, 8, 0, 0, 0, f.now.Location())
	f.attempt("only-1", "only", "translate", "correct", "child", yesterday)

	before := f.today()
	if before.SchedulerVersion != "ladder_v1" || len(before.Items) != 1 {
		t.Fatalf("首次生成应为 ladder_v1 且含 1 题：version=%q items=%+v", before.SchedulerVersion, before.Items)
	}
	t.Setenv("WORDY_REVIEW_SCHEDULER", "ladder_v2")
	after := f.today()
	if after.SchedulerVersion != "ladder_v1" {
		t.Fatalf("当日计划版本被切换：%q，期望仍为持久化的 ladder_v1", after.SchedulerVersion)
	}
	if len(after.Items) != 1 || after.Items[0].CardID != "only" {
		t.Fatalf("当日计划题目被改变：%+v", after.Items)
	}
}
