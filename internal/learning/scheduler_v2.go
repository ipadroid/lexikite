package learning

import (
	"fmt"
	"time"
)

// ladderV2 为双时间轴调度器（默认关闭，经 WORDY_REVIEW_SCHEDULER=ladder_v2 显式开启）：
// 长期到期 DueDate 是家庭时区自然日（AddDate），短时重试 RetryAt 是绝对时间；
// 只有达到真实长期到期日、当天未推进过的独立答对才升阶（间隔 1/3/7/14/30/60 天）。
// 与 R10 learningMetrics 口径一致：typing 不参与、different 不降阶只标记待核对。

var v2Intervals = [...]int{1, 3, 7, 14, 30, 60}

func localDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// ApplyLadderV2Transition 是从 Evaluate 抽出的单步状态转移，供重放、投影增量维护与
// 投影全历史重放共用。返回 (新状态, 是否应存入状态表)：typing 与未知 result 与原
// Evaluate 一样不产生/不更新状态（原状态原样保留）。
func ApplyLadderV2Transition(existing CardState, a TimedReviewAttempt, loc *time.Location) (CardState, bool) {
	if a.Attempt.Mode == "typing" {
		return existing, false
	}
	s := existing
	day := localDay(a.When, loc)
	date := day.Format(DateFormat)
	s.AttemptsCount++
	s.LastAttemptAt = a.Attempt.CreatedAt
	s.LastResult = a.Attempt.Result
	s.LastAttemptID = a.Attempt.ID
	switch a.Attempt.Result {
	case "different":
		s.NeedsReview = true
		s.Reason = "与参考表达不同，请核对"
	case "incorrect", "revealed", "assisted":
		s.NeedsReview = false
		if !s.NeedsRetry {
			drop := 2
			if a.Attempt.Result == "assisted" {
				drop = 1
			}
			s.Stage = max(0, s.Stage-drop)
		}
		s.NeedsRetry = true
		s.RetryAt = a.When.Add(10 * time.Minute)
		// 错误后次日复测；已有更早的长期到期不推远。
		tomorrow := day.AddDate(0, 0, 1).Format(DateFormat)
		if s.DueDate == "" || s.DueDate > tomorrow {
			s.DueDate = tomorrow
		}
		s.Reason = "稍后再试一次，明天继续巩固"
	case "correct":
		// 旧数据中若有 hint/reveal 不一致，不允许推进。
		if a.Attempt.Hint || a.Attempt.Revealed {
			return s, true
		}
		s.NeedsReview = false
		if s.NeedsRetry {
			if a.When.Before(s.RetryAt) {
				s.Reason = "已当场答对，稍后再独立试一次"
				return s, true
			}
			s.NeedsRetry = false
			s.RetryAt = time.Time{}
			s.QualifiedAt = a.When // 当天不再推进
			// 解除短时重试不升阶；长期到期为次日或原来更早（二者取较早）。
			tomorrow := day.AddDate(0, 0, 1).Format(DateFormat)
			if s.DueDate == "" || s.DueDate > tomorrow {
				s.DueDate = tomorrow
			}
			s.Reason = "短时巩固完成，明天复测"
			return s, true
		}
		lastAdvance := ""
		if !s.QualifiedAt.IsZero() {
			lastAdvance = localDay(s.QualifiedAt, loc).Format(DateFormat)
		}
		if (s.DueDate == "" || date >= s.DueDate) && date != lastAdvance {
			s.Stage = min(s.Stage+1, len(v2Intervals))
			s.QualifiedAt = a.When
			s.DueDate = day.AddDate(0, 0, v2Intervals[s.Stage-1]).Format(DateFormat)
			s.Reason = "独立答对，进入下一巩固阶段"
		} else {
			s.Reason = "提前练习已记录，不改变下次复习日期"
		}
	default:
		return existing, false
	}
	return s, true
}

// EvaluateLadderV2 评估 ladder_v2 状态（有界重放 + finalize）。
func EvaluateLadderV2(attempts []ReviewAttempt, loc *time.Location, now time.Time) map[Pair]CardState {
	return FinalizeLadderV2(ReplayLadderV2Core(attempts, loc, now, true), loc, now)
}

// ReplayLadderV2Core 重放核心状态（不做 finalize）；bounded=true 时与 Evaluate 一样在
// 超过 now 后停止，bounded=false 时重放全部历史（投影全量重建用）。
func ReplayLadderV2Core(attempts []ReviewAttempt, loc *time.Location, now time.Time, bounded bool) map[Pair]CardState {
	states := map[Pair]CardState{}
	for _, a := range OrderedAttempts(attempts) {
		if bounded && a.When.After(now) {
			break
		}
		pair := Pair{a.Attempt.CardID, a.Attempt.Mode}
		if s, ok := ApplyLadderV2Transition(states[pair], a, loc); ok {
			states[pair] = s
		}
	}
	return states
}

// FinalizeLadderV2 由核心状态计算展示字段（原 Evaluate 收尾循环）。
func FinalizeLadderV2(states map[Pair]CardState, loc *time.Location, now time.Time) map[Pair]CardState {
	today := localDay(now, loc).Format(DateFormat)
	for pair, s := range states {
		s.IsShortTermRetryDue = s.NeedsRetry && !now.Before(s.RetryAt)
		s.IsDueToday = s.DueDate != "" && s.DueDate <= today
		if s.NeedsRetry {
			s.DueAt = s.RetryAt
		} else if s.DueDate != "" {
			s.DueAt, _ = time.ParseInLocation(DateFormat, s.DueDate, loc)
		}
		s.OverdueDays = 0
		if s.DueDate != "" {
			s.OverdueDays = max(0, -ReviewDayDifference(today, s.DueDate))
		}
		s.MasteryLabel = "学习中"
		if s.Stage > 0 {
			s.MasteryLabel = "待巩固"
		}
		if s.Stage >= 3 && !s.NeedsRetry && !s.NeedsReview {
			s.MasteryLabel = "已巩固"
		}
		switch {
		case s.NeedsRetry && now.Before(s.RetryAt):
			s.NextReviewLabel = "稍后再试"
		case s.IsShortTermRetryDue:
			s.NextReviewLabel = "现在可以再试"
		case s.NeedsReview:
			s.NextReviewLabel = "待核对表达"
		case s.DueDate == "":
			s.NextReviewLabel = "继续学习"
		case s.IsDueToday:
			s.NextReviewLabel = "今天复习"
		default:
			d := ReviewDayDifference(today, s.DueDate)
			if d == 1 {
				s.NextReviewLabel = "明天复习"
			} else {
				s.NextReviewLabel = fmt.Sprintf("%d 天后", d)
			}
		}
		s.DetailNote = s.Reason
		states[pair] = s
	}
	return states
}
