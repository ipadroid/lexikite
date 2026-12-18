package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

// AssignmentMistake 表示某学习档案在任务中的一道错题明细。
type AssignmentMistake struct {
	Position  int    `json:"position"`
	CardID    string `json:"cardId"`
	Word      string `json:"word"`
	Meaning   string `json:"meaning"`
	Mode      string `json:"mode"`
	Answer    string `json:"answer"`
	Result    string `json:"result"`
	Reference string `json:"reference"`
}

// AssignmentLearnerReport 表示单个被分派学习档案在任务报告中的详细表现。
// CorrectCount/Accuracy 与 AssignmentTargetView 兼容字段同口径（新 metrics 口径）；
// typing/different 不入分母，真实空值见 metrics.independentAccuracy。
type AssignmentLearnerReport struct {
	LearnerID      string              `json:"learnerId"`
	LearnerName    string              `json:"learnerName"`
	AvatarOrColor  string              `json:"avatarOrColor,omitempty"`
	Status         string              `json:"status"`
	RunID          string              `json:"runId,omitempty"`
	StartedAt      string              `json:"startedAt,omitempty"`
	CompletedAt    string              `json:"completedAt,omitempty"`
	TotalQuestions int                 `json:"totalQuestions"`
	AnsweredCount  int                 `json:"answeredCount"`
	CorrectCount   int                 `json:"correctCount"`
	Accuracy       float64             `json:"accuracy"`
	Metrics        learningMetrics     `json:"metrics"`
	RetryCount     int                 `json:"retryCount"`
	Mistakes       []AssignmentMistake `json:"mistakes"`
}

// AssignmentReportSummary 表示家庭任务的整体汇总指标。
// AverageAccuracy 自 R10 起为新口径平均（仅 assessed>0 的孩子）；
// AverageIndependentAccuracy 与其同值但无 assessed 时为 null，
// LegacyAverageAccuracy 保留旧口径平均（completed 计正确、分母全部已答）。
type AssignmentReportSummary struct {
	TotalLearners              int             `json:"totalLearners"`
	CompletedCount             int             `json:"completedCount"`
	InProgressCount            int             `json:"inProgressCount"`
	PendingCount               int             `json:"pendingCount"`
	OverdueCount               int             `json:"overdueCount"`
	WithdrawnCount             int             `json:"withdrawnCount"`
	AverageAccuracy            float64         `json:"averageAccuracy"`
	AverageIndependentAccuracy *float64        `json:"averageIndependentAccuracy"`
	LegacyAverageAccuracy      *float64        `json:"legacyAverageAccuracy"`
	Metrics                    learningMetrics `json:"metrics"`
}

// AssignmentReportResponse 表示家庭任务报告完整响应。
type AssignmentReportResponse struct {
	Assignment AssignmentView            `json:"assignment"`
	Summary    AssignmentReportSummary   `json:"summary"`
	Learners   []AssignmentLearnerReport `json:"learners"`
}

// CoverageMetrics 表示教材/册次/单元的统一覆盖率统计指标。
type CoverageMetrics struct {
	TotalCards      int     `json:"totalCards"`
	PracticedCards  int     `json:"practicedCards"`
	MasteredCards   int     `json:"masteredCards"`
	CoveragePercent float64 `json:"coveragePercent"`
	MasteryPercent  float64 `json:"masteryPercent"`
	Completed       bool    `json:"completed"`
}

// UnitCoverageNode 表示单元卡片库的覆盖率统计。
type UnitCoverageNode struct {
	CollectionID    string `json:"collectionId"`
	Name            string `json:"name"`
	UnitCode        string `json:"unitCode,omitempty"`
	SortOrder       int    `json:"sortOrder"`
	CourseSectionID string `json:"courseSectionId,omitempty"`
	CoverageMetrics
}

// SectionCoverageNode 表示教材册次的覆盖率统计。
type SectionCoverageNode struct {
	SectionID string `json:"sectionId"`
	CourseID  string `json:"courseId"`
	Name      string `json:"name"`
	Code      string `json:"code,omitempty"`
	SortOrder int    `json:"sortOrder"`
	CoverageMetrics
	Units []UnitCoverageNode `json:"units"`
}

// CourseCoverageNode 表示整本教材的覆盖率统计。
type CourseCoverageNode struct {
	CourseID  string `json:"courseId"`
	Name      string `json:"name"`
	Publisher string `json:"publisher,omitempty"`
	Stage     string `json:"stage,omitempty"`
	SortOrder int    `json:"sortOrder"`
	CoverageMetrics
	Sections []SectionCoverageNode `json:"sections"`
}

// CourseCoverageReportResponse 表示按学习档案统计的教材/册次/单元覆盖率报告。
type CourseCoverageReportResponse struct {
	LearnerID   string               `json:"learnerId"`
	LearnerName string               `json:"learnerName"`
	Courses     []CourseCoverageNode `json:"courses"`
	Unassigned  []UnitCoverageNode   `json:"unassigned"`
}

func (s *store) reportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/assignments/{id}/report", s.getAssignmentReport)
	mux.HandleFunc("GET /api/reports/course-coverage", s.getCourseCoverageReport)
}

func (s *store) getAssignmentReport(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}
	if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
		http.Error(w, "学生模式不可查看家庭任务报告", 403)
		return
	}

	// 报表全程纯读（buildAssignmentView/loadAssignmentRow 仅 SELECT），读事务走读池快照。
	tx, err := s.reader().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()

	row, err := loadAssignmentRow(tx, u.ID, r.PathValue("id"))
	if err != nil {
		writePracticeError(w, err)
		return
	}
	now := time.Now().UTC()
	view, err := buildAssignmentView(tx, row, "", now)
	if err != nil {
		writePracticeError(w, err)
		return
	}

	var paperRaw []byte
	if err := tx.QueryRow("SELECT body FROM practice_papers WHERE id=?", row.paperID).Scan(&paperRaw); err != nil {
		writePracticeError(w, err)
		return
	}
	var paper practicePaper
	if err := json.Unmarshal(paperRaw, &paper); err != nil {
		writePracticeError(w, err)
		return
	}

	summary := AssignmentReportSummary{TotalLearners: len(view.Targets)}
	learners := make([]AssignmentLearnerReport, 0, len(view.Targets))
	var accuracySum float64
	accuracyCount := 0
	var legacyAccuracySum float64
	legacyAccuracyCount := 0
	var aggMetrics learningMetrics

	for _, target := range view.Targets {
		switch target.Status {
		case assignmentStatusCompleted:
			summary.CompletedCount++
		case assignmentStatusInProgress:
			summary.InProgressCount++
		case assignmentStatusPending:
			summary.PendingCount++
		case assignmentStatusOverdue:
			summary.OverdueCount++
		case assignmentStatusWithdrawn:
			summary.WithdrawnCount++
		}
		aggMetrics.addMetrics(target.Metrics)
		if target.Metrics.Accuracy != nil {
			accuracySum += *target.Metrics.Accuracy
			accuracyCount++
		}
		if target.Metrics.LegacyAccuracy != nil {
			legacyAccuracySum += *target.Metrics.LegacyAccuracy
			legacyAccuracyCount++
		}

		mistakes := []AssignmentMistake{}
		retryCount := 0
		if target.RunID != "" {
			if err := tx.QueryRow("SELECT COUNT(*) FROM practice_runs WHERE retry_of=? AND learner_id=?", target.RunID, target.LearnerID).Scan(&retryCount); err != nil {
				writePracticeError(w, err)
				return
			}
			run, err := readPracticeRun(tx, target.LearnerID, target.RunID)
			if err == nil {
				for i, resp := range run.answers {
					// correct/completed 不算错题；different 待核对单独计数（见 metrics），不列入错题。
					if resp.Feedback.Result == "correct" || resp.Feedback.Result == "completed" || resp.Feedback.Result == "different" {
						continue
					}
					q := paper.Questions[run.positions[i]]
					mistakes = append(mistakes, AssignmentMistake{
						Position:  i,
						CardID:    q.Card.ID,
						Word:      q.Card.Word,
						Meaning:   q.Card.Meaning,
						Mode:      q.Mode,
						Answer:    resp.Attempt,
						Result:    resp.Feedback.Result,
						Reference: resp.Feedback.Reference,
					})
				}
			}
		}

		learners = append(learners, AssignmentLearnerReport{
			LearnerID:      target.LearnerID,
			LearnerName:    target.LearnerName,
			AvatarOrColor:  target.AvatarOrColor,
			Status:         target.Status,
			RunID:          target.RunID,
			StartedAt:      target.StartedAt,
			CompletedAt:    target.CompletedAt,
			TotalQuestions: target.TotalQuestions,
			AnsweredCount:  target.AnsweredCount,
			CorrectCount:   target.CorrectCount,
			Accuracy:       target.Accuracy,
			Metrics:        target.Metrics,
			RetryCount:     retryCount,
			Mistakes:       mistakes,
		})
	}
	aggMetrics.recalc()
	summary.Metrics = aggMetrics
	if accuracyCount > 0 {
		v := roundOneDecimal(accuracySum / float64(accuracyCount))
		summary.AverageAccuracy = v
		summary.AverageIndependentAccuracy = &v
	}
	if legacyAccuracyCount > 0 {
		v := roundOneDecimal(legacyAccuracySum / float64(legacyAccuracyCount))
		summary.LegacyAverageAccuracy = &v
	}

	writeJSON(w, 200, AssignmentReportResponse{
		Assignment: view,
		Summary:    summary,
		Learners:   learners,
	})
}

func calcCoverageMetrics(cardIDs []string, practiced map[string]bool, mastered map[string]bool) CoverageMetrics {
	total := len(cardIDs)
	if total == 0 {
		return CoverageMetrics{}
	}
	pCount := 0
	mCount := 0
	for _, cid := range cardIDs {
		if practiced[cid] {
			pCount++
		}
		if mastered[cid] {
			mCount++
		}
	}
	return CoverageMetrics{
		TotalCards:      total,
		PracticedCards:  pCount,
		MasteredCards:   mCount,
		CoveragePercent: roundOneDecimal(float64(pCount) * 100 / float64(total)),
		MasteryPercent:  roundOneDecimal(float64(mCount) * 100 / float64(total)),
		// 核心业务规则：只有该范围内全部卡片均实际作答过，才标为已完成；抽题任务绝不将整册或整单元标为已学完。
		Completed: pCount >= total,
	}
}

func (s *store) getCourseCoverageReport(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}

	requestedLearnerID := strings.TrimSpace(r.URL.Query().Get("learnerId"))
	var learner Learner
	if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
		active, err := s.resolveActiveLearner(u)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if requestedLearnerID != "" && requestedLearnerID != active.ID {
			http.Error(w, "学生模式仅可查看当前学习档案的教材覆盖率报告", 403)
			return
		}
		learner = active
	} else if requestedLearnerID != "" {
		foundLearner, found, err := s.rootStore().getLearnerContext(r.Context(), u.ID, requestedLearnerID)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if !found {
			http.Error(w, "学习档案不存在", 404)
			return
		}
		learner = foundLearner
	} else {
		active, err := s.resolveActiveLearner(u)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		learner = active
	}

	defaultID, err := s.defaultLearnerID(u.ID)
	if err != nil {
		writePracticeError(w, err)
		return
	}

	// 覆盖率报表全程纯读（loadLearnerAttempts 仅 SELECT；前置 resolveActiveLearner 可能补建档案仍走写池）。
	tx, err := s.reader().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()

	courses, err := loadPracticeRecords[Course](tx, practiceRecordsQuery, u.ID, "courses")
	if err != nil {
		writePracticeError(w, err)
		return
	}
	sections, err := loadPracticeRecords[CourseSection](tx, practiceRecordsQuery, u.ID, "course_sections")
	if err != nil {
		writePracticeError(w, err)
		return
	}
	collections, err := loadPracticeRecords[Collection](tx, practiceRecordsQuery, u.ID, "collections")
	if err != nil {
		writePracticeError(w, err)
		return
	}
	cards, err := loadPracticeRecords[Card](tx, practiceRecordsQuery, u.ID, "cards")
	if err != nil {
		writePracticeError(w, err)
		return
	}
	// R13 第二步：覆盖率作答来源切换到 attempts_v2 为主合并读取（按 learner 过滤、空归属默认并入去重）。
	attempts, err := loadLearnerAttempts(tx, u.ID, learner.ID, nil)
	if err != nil {
		writePracticeError(w, err)
		return
	}

	// 统计该学习档案实际作答过的卡片（practiced）及最近一次作答是否掌握（mastered）
	practiced := map[string]bool{}
	latestByCard := map[string]coverageCardLatest{}
	for _, attempt := range attempts {
		if attempt.LearnerID != learner.ID && !(attempt.LearnerID == "" && learner.ID == defaultID) {
			continue
		}
		practiced[attempt.CardID] = true
		when, err := time.Parse(time.RFC3339Nano, attempt.CreatedAt)
		if err != nil {
			continue
		}
		prev, exists := latestByCard[attempt.CardID]
		if !exists || when.After(prev.when) || (when.Equal(prev.when) && attempt.ID > prev.id) {
			latestByCard[attempt.CardID] = coverageCardLatest{when: when, id: attempt.ID, result: attempt.Result}
		}
	}

	// 兼容 typing 题型：typing 作答仅写入 practice_responses，不写入 attempts，因此一并纳入已实际作答卡片集合
	if err := mergePracticeRunCardCoverage(tx, u.ID, learner.ID, practiced, latestByCard); err != nil {
		writePracticeError(w, err)
		return
	}

	mastered := map[string]bool{}
	for cardID, latest := range latestByCard {
		// 掌握只认独立答对 correct；typing(completed) 只计 practiced，不推进掌握。
		if latest.result == "correct" {
			mastered[cardID] = true
		}
	}

	// 按卡片库聚合未删除卡片
	cardsByCollection := map[string][]string{}
	for _, card := range cards {
		if card.Deleted {
			continue
		}
		cardsByCollection[card.CollectionID] = append(cardsByCollection[card.CollectionID], card.ID)
	}

	// 过滤有效教材、册次、卡片库并建立层级映射
	validCourses := map[string]Course{}
	activeCourseList := []Course{}
	for _, c := range courses {
		if !c.Deleted && !c.Archived {
			validCourses[c.ID] = c
			activeCourseList = append(activeCourseList, c)
		}
	}
	sort.Slice(activeCourseList, func(i, j int) bool {
		if activeCourseList[i].SortOrder != activeCourseList[j].SortOrder {
			return activeCourseList[i].SortOrder < activeCourseList[j].SortOrder
		}
		if activeCourseList[i].Name != activeCourseList[j].Name {
			return activeCourseList[i].Name < activeCourseList[j].Name
		}
		return activeCourseList[i].ID < activeCourseList[j].ID
	})

	validSections := map[string]CourseSection{}
	sectionsByCourse := map[string][]CourseSection{}
	for _, sec := range sections {
		if sec.Deleted || sec.Archived {
			continue
		}
		if _, ok := validCourses[sec.CourseID]; !ok {
			continue
		}
		validSections[sec.ID] = sec
		sectionsByCourse[sec.CourseID] = append(sectionsByCourse[sec.CourseID], sec)
	}
	for cid := range sectionsByCourse {
		list := sectionsByCourse[cid]
		sort.Slice(list, func(i, j int) bool {
			if list[i].SortOrder != list[j].SortOrder {
				return list[i].SortOrder < list[j].SortOrder
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].ID < list[j].ID
		})
		sectionsByCourse[cid] = list
	}

	unitsBySection := map[string][]Collection{}
	unassignedCollections := []Collection{}
	for _, col := range collections {
		if col.Deleted || col.Archived {
			continue
		}
		if col.CourseSectionID != "" {
			if _, ok := validSections[col.CourseSectionID]; ok {
				unitsBySection[col.CourseSectionID] = append(unitsBySection[col.CourseSectionID], col)
				continue
			}
		}
		unassignedCollections = append(unassignedCollections, col)
	}
	sortCollections := func(list []Collection) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].SortOrder != list[j].SortOrder {
				return list[i].SortOrder < list[j].SortOrder
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].ID < list[j].ID
		})
	}
	for sid := range unitsBySection {
		sortCollections(unitsBySection[sid])
	}
	sortCollections(unassignedCollections)

	courseNodes := make([]CourseCoverageNode, 0, len(activeCourseList))
	for _, course := range activeCourseList {
		courseCardIDs := []string{}
		secList := sectionsByCourse[course.ID]
		sectionNodes := make([]SectionCoverageNode, 0, len(secList))
		for _, sec := range secList {
			sectionCardIDs := []string{}
			colList := unitsBySection[sec.ID]
			unitNodes := make([]UnitCoverageNode, 0, len(colList))
			for _, col := range colList {
				unitCards := cardsByCollection[col.ID]
				sectionCardIDs = append(sectionCardIDs, unitCards...)
				unitNodes = append(unitNodes, UnitCoverageNode{
					CollectionID:    col.ID,
					Name:            col.Name,
					UnitCode:        col.UnitCode,
					SortOrder:       col.SortOrder,
					CourseSectionID: col.CourseSectionID,
					CoverageMetrics: calcCoverageMetrics(unitCards, practiced, mastered),
				})
			}
			courseCardIDs = append(courseCardIDs, sectionCardIDs...)
			sectionNodes = append(sectionNodes, SectionCoverageNode{
				SectionID:       sec.ID,
				CourseID:        sec.CourseID,
				Name:            sec.Name,
				Code:            sec.Code,
				SortOrder:       sec.SortOrder,
				CoverageMetrics: calcCoverageMetrics(sectionCardIDs, practiced, mastered),
				Units:           unitNodes,
			})
		}
		courseNodes = append(courseNodes, CourseCoverageNode{
			CourseID:        course.ID,
			Name:            course.Name,
			Publisher:       course.Publisher,
			Stage:           course.Stage,
			SortOrder:       course.SortOrder,
			CoverageMetrics: calcCoverageMetrics(courseCardIDs, practiced, mastered),
			Sections:        sectionNodes,
		})
	}

	unassignedNodes := make([]UnitCoverageNode, 0, len(unassignedCollections))
	for _, col := range unassignedCollections {
		unitCards := cardsByCollection[col.ID]
		unassignedNodes = append(unassignedNodes, UnitCoverageNode{
			CollectionID:    col.ID,
			Name:            col.Name,
			UnitCode:        col.UnitCode,
			SortOrder:       col.SortOrder,
			CoverageMetrics: calcCoverageMetrics(unitCards, practiced, mastered),
		})
	}

	writeJSON(w, 200, CourseCoverageReportResponse{
		LearnerID:   learner.ID,
		LearnerName: learner.Name,
		Courses:     courseNodes,
		Unassigned:  unassignedNodes,
	})
}

type coverageCardLatest struct {
	when   time.Time
	id     string
	result string
}

func mergePracticeRunCardCoverage(
	tx *sql.Tx,
	ownerID, learnerID string,
	practiced map[string]bool,
	latestByCard map[string]coverageCardLatest,
) error {
	rows, err := tx.Query(`SELECT r.id, r.positions, r.updated_at, p.body
		FROM practice_runs r
		JOIN practice_papers p ON p.id = r.paper_id
		WHERE r.learner_id = ? AND p.author_id = ?`, learnerID, ownerID)
	if err != nil {
		return err
	}
	type runInfo struct {
		id        string
		positions []int
		updatedAt string
		paper     practicePaper
	}
	var runs []runInfo
	for rows.Next() {
		var id, updatedAt string
		var posRaw, paperRaw []byte
		if err := rows.Scan(&id, &posRaw, &updatedAt, &paperRaw); err != nil {
			rows.Close()
			return err
		}
		var pos []int
		var paper practicePaper
		if json.Unmarshal(posRaw, &pos) != nil || json.Unmarshal(paperRaw, &paper) != nil {
			continue
		}
		runs = append(runs, runInfo{id: id, positions: pos, updatedAt: updatedAt, paper: paper})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, run := range runs {
		respRows, err := tx.Query("SELECT position, body FROM practice_responses WHERE run_id=? ORDER BY position", run.id)
		if err != nil {
			return err
		}
		when, _ := time.Parse(time.RFC3339Nano, run.updatedAt)
		for respRows.Next() {
			var pos int
			var body []byte
			if err := respRows.Scan(&pos, &body); err != nil {
				respRows.Close()
				return err
			}
			if pos < 0 || pos >= len(run.positions) {
				continue
			}
			qIdx := run.positions[pos]
			if qIdx < 0 || qIdx >= len(run.paper.Questions) {
				continue
			}
			q := run.paper.Questions[qIdx]
			if q.Mode != "typing" {
				continue
			}
			var resp practiceResponse
			if json.Unmarshal(body, &resp) != nil {
				continue
			}
			// typing 只记录活动（practiced），不改写客观作答的 latestByCard，
			// 也不以 run.updated_at 冒充逐题时间覆盖真实判分结果。
			_ = when
			practiced[q.Card.ID] = true
		}
		respRows.Close()
		if err := respRows.Err(); err != nil {
			return err
		}
	}
	return nil
}
