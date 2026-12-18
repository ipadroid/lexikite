package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	assignmentStatusPending    = "pending"
	assignmentStatusInProgress = "in_progress"
	assignmentStatusCompleted  = "completed"
	assignmentStatusOverdue    = "overdue"
	assignmentStatusWithdrawn  = "withdrawn"
)

// AssignmentTargetView 表示单个学习档案在家庭任务中的进度与状态。
// AnsweredCount/CorrectCount/Accuracy 为兼容字段：AnsweredCount 仍为全部已答进度；
// CorrectCount/Accuracy 自 R10 起与 metrics 新口径一致（仅 independent correct 计入分子，
// assessed=correct+assisted+incorrect+revealed 为分母，typing/different 不入分母；
// 无 assessed 时 Accuracy=0 仅为兼容占位，真实空值见 metrics.independentAccuracy=null）。
// 旧口径（completed 计正确、分母为全部已答）保留在 metrics.legacyCorrect/legacyAccuracy。
type AssignmentTargetView struct {
	ID             string          `json:"id"`
	AssignmentID   string          `json:"assignmentId"`
	LearnerID      string          `json:"learnerId"`
	LearnerName    string          `json:"learnerName"`
	AvatarOrColor  string          `json:"avatarOrColor,omitempty"`
	RunID          string          `json:"runId,omitempty"`
	Status         string          `json:"status"`
	TotalQuestions int             `json:"totalQuestions"`
	AnsweredCount  int             `json:"answeredCount"`
	CorrectCount   int             `json:"correctCount"`
	Accuracy       float64         `json:"accuracy"`
	Metrics        learningMetrics `json:"metrics"`
	StartedAt      string          `json:"startedAt,omitempty"`
	CompletedAt    string          `json:"completedAt,omitempty"`
	UpdatedAt      string          `json:"updatedAt"`
}

// AssignmentView 表示家庭任务详情与汇总状态。
type AssignmentView struct {
	ID              string                 `json:"id"`
	Title           string                 `json:"title"`
	PaperID         string                 `json:"paperId"`
	CourseID        string                 `json:"courseId,omitempty"`
	CourseSectionID string                 `json:"courseSectionId,omitempty"`
	CollectionIDs   []string               `json:"collectionIds"`
	CollectionNames []string               `json:"collectionNames"`
	DueAt           string                 `json:"dueAt,omitempty"`
	ExamMode        bool                   `json:"examMode,omitempty"`
	Status          string                 `json:"status"`
	Withdrawn       bool                   `json:"withdrawn"`
	WithdrawnAt     string                 `json:"withdrawnAt,omitempty"`
	TotalQuestions  int                    `json:"totalQuestions"`
	CreatedAt       string                 `json:"createdAt"`
	UpdatedAt       string                 `json:"updatedAt"`
	Targets         []AssignmentTargetView `json:"targets"`
}

type createAssignmentInput struct {
	Title           string         `json:"title"`
	CourseSectionID string         `json:"courseSectionId,omitempty"`
	CollectionIDs   []string       `json:"collectionIds,omitempty"`
	LearnerIDs      []string       `json:"learnerIds"`
	DueAt           string         `json:"dueAt,omitempty"`
	ExamMode        bool           `json:"examMode,omitempty"`
	Scope           string         `json:"scope,omitempty"`
	Selection       string         `json:"selection,omitempty"`
	CardIDs         []string       `json:"cardIds,omitempty"`
	Counts          map[string]int `json:"counts"`
	RequestID       string         `json:"requestId,omitempty"`
}

type assignmentRow struct {
	id              string
	ownerID         string
	paperID         string
	title           string
	courseID        string
	courseSectionID string
	collectionIDs   []string
	collectionNames []string
	dueAt           string
	examMode        bool
	withdrawn       bool
	withdrawnAt     string
	createdAt       string
	updatedAt       string
}

func (s *store) initAssignments() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS assignments(
		id TEXT PRIMARY KEY,
		owner_id TEXT NOT NULL,
		paper_id TEXT NOT NULL,
		title TEXT NOT NULL,
		course_id TEXT NOT NULL DEFAULT '',
		course_section_id TEXT NOT NULL DEFAULT '',
		collection_ids TEXT NOT NULL DEFAULT '[]',
		collection_names TEXT NOT NULL DEFAULT '[]',
		due_at TEXT NOT NULL DEFAULT '',
		exam_mode INTEGER NOT NULL DEFAULT 0,
		withdrawn INTEGER NOT NULL DEFAULT 0,
		withdrawn_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS assignments_owner ON assignments(owner_id, created_at DESC, id);
	CREATE TABLE IF NOT EXISTS assignment_targets(
		id TEXT PRIMARY KEY,
		assignment_id TEXT NOT NULL,
		owner_id TEXT NOT NULL,
		learner_id TEXT NOT NULL,
		run_id TEXT NOT NULL DEFAULT '',
		started_at TEXT NOT NULL DEFAULT '',
		completed_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		UNIQUE(assignment_id, learner_id)
	);
	CREATE INDEX IF NOT EXISTS assignment_targets_assignment ON assignment_targets(assignment_id, created_at ASC, id);
	CREATE INDEX IF NOT EXISTS assignment_targets_learner ON assignment_targets(learner_id, created_at DESC, id);
	CREATE INDEX IF NOT EXISTS assignment_targets_run ON assignment_targets(run_id);`)
	if err != nil {
		return err
	}
	return s.ensureAssignmentColumns()
}

func (s *store) ensureAssignmentColumns() error {
	rows, err := s.Query("PRAGMA table_info(assignments)")
	if err != nil {
		return err
	}
	hasExamMode := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "exam_mode" {
			hasExamMode = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !hasExamMode {
		if _, err := s.Exec("ALTER TABLE assignments ADD COLUMN exam_mode INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) assignmentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/assignments", s.createAssignment)
	mux.HandleFunc("GET /api/assignments", s.listAssignments)
	mux.HandleFunc("GET /api/assignments/{id}", s.getAssignment)
	mux.HandleFunc("POST /api/assignments/{id}/withdraw", s.withdrawAssignment)
	mux.HandleFunc("POST /api/assignments/{id}/start", s.startAssignment)
}

// ensureAssignmentRunActive 校验练习 run（含其错题重练链路）若隶属于家庭任务，该任务尚未被家长撤回，且测验模式下不允许提示或查看答案。
func ensureAssignmentRunActive(tx *sql.Tx, runID, retryOf string, revealed, hint bool) error {
	rootRunID := runID
	parent := retryOf
	for depth := 0; depth < 16 && parent != ""; depth++ {
		rootRunID = parent
		var nextParent string
		err := tx.QueryRow("SELECT retry_of FROM practice_runs WHERE id=?", rootRunID).Scan(&nextParent)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		parent = nextParent
	}
	var withdrawn, examMode int
	err := tx.QueryRow(`SELECT a.withdrawn, a.exam_mode
		FROM assignment_targets t
		JOIN assignments a ON a.id = t.assignment_id
		WHERE t.run_id = ?`, rootRunID).Scan(&withdrawn, &examMode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if withdrawn != 0 {
		return practiceIssue{409, "该任务已被家长撤回，无法继续作答"}
	}
	if examMode != 0 && (revealed || hint) {
		return practiceIssue{400, "测验模式不允许提示或查看答案"}
	}
	return nil
}

// markAssignmentTargetCompleted 在主作答完成最后一题时记录完成时间。
func markAssignmentTargetCompleted(tx *sql.Tx, runID, completedAt string) error {
	_, err := tx.Exec(`UPDATE assignment_targets
		SET completed_at = CASE WHEN completed_at = '' THEN ? ELSE completed_at END,
		    updated_at = ?
		WHERE run_id = ?`, completedAt, completedAt, runID)
	return err
}

func parseAssignmentDueAt(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

func computeAssignmentTargetStatus(withdrawn bool, dueAt, runID string, answered, total int, completedAt string, now time.Time) string {
	if total > 0 && (answered >= total || completedAt != "") {
		return assignmentStatusCompleted
	}
	if withdrawn {
		return assignmentStatusWithdrawn
	}
	if due, ok := parseAssignmentDueAt(dueAt); ok && now.After(due) {
		return assignmentStatusOverdue
	}
	if runID != "" {
		return assignmentStatusInProgress
	}
	return assignmentStatusPending
}

func computeAssignmentStatus(withdrawn bool, targets []AssignmentTargetView) string {
	if withdrawn {
		return assignmentStatusWithdrawn
	}
	if len(targets) == 0 {
		return assignmentStatusPending
	}
	allCompleted := true
	hasOverdue := false
	hasStarted := false
	for _, t := range targets {
		if t.Status != assignmentStatusCompleted {
			allCompleted = false
		}
		if t.Status == assignmentStatusOverdue {
			hasOverdue = true
		}
		if t.Status == assignmentStatusInProgress || t.Status == assignmentStatusCompleted {
			hasStarted = true
		}
	}
	if allCompleted {
		return assignmentStatusCompleted
	}
	if hasOverdue {
		return assignmentStatusOverdue
	}
	if hasStarted {
		return assignmentStatusInProgress
	}
	return assignmentStatusPending
}

func loadAssignmentRow(tx *sql.Tx, ownerID, assignmentID string) (assignmentRow, error) {
	var row assignmentRow
	var colIDsRaw, colNamesRaw string
	var withdrawn, examMode int
	err := tx.QueryRow(`SELECT id,owner_id,paper_id,title,course_id,course_section_id,collection_ids,collection_names,due_at,exam_mode,withdrawn,withdrawn_at,created_at,updated_at
		FROM assignments WHERE id=? AND owner_id=?`, assignmentID, ownerID).
		Scan(&row.id, &row.ownerID, &row.paperID, &row.title, &row.courseID, &row.courseSectionID,
			&colIDsRaw, &colNamesRaw, &row.dueAt, &examMode, &withdrawn, &row.withdrawnAt, &row.createdAt, &row.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return row, practiceIssue{404, "家庭任务不存在"}
	}
	if err != nil {
		return row, err
	}
	row.examMode = examMode != 0
	row.withdrawn = withdrawn != 0
	_ = json.Unmarshal([]byte(colIDsRaw), &row.collectionIDs)
	_ = json.Unmarshal([]byte(colNamesRaw), &row.collectionNames)
	if row.collectionIDs == nil {
		row.collectionIDs = []string{}
	}
	if row.collectionNames == nil {
		row.collectionNames = []string{}
	}
	return row, nil
}

func buildAssignmentView(tx *sql.Tx, row assignmentRow, filterLearnerID string, now time.Time) (AssignmentView, error) {
	var paperRaw []byte
	if err := tx.QueryRow("SELECT body FROM practice_papers WHERE id=?", row.paperID).Scan(&paperRaw); err != nil {
		return AssignmentView{}, err
	}
	var paper practicePaper
	if err := json.Unmarshal(paperRaw, &paper); err != nil {
		return AssignmentView{}, err
	}
	totalQuestions := len(paper.Questions)

	query := `SELECT t.id,t.assignment_id,t.learner_id,COALESCE(l.name,''),COALESCE(l.avatar_or_color,''),
		t.run_id,t.started_at,t.completed_at,t.updated_at
		FROM assignment_targets t
		LEFT JOIN learners l ON l.id = t.learner_id
		WHERE t.assignment_id=?`
	args := []any{row.id}
	if filterLearnerID != "" {
		query += " AND t.learner_id=?"
		args = append(args, filterLearnerID)
	}
	query += " ORDER BY t.created_at ASC, t.id ASC"

	rows, err := tx.Query(query, args...)
	if err != nil {
		return AssignmentView{}, err
	}
	defer rows.Close()

	targets := []AssignmentTargetView{}
	for rows.Next() {
		var t AssignmentTargetView
		if err := rows.Scan(&t.ID, &t.AssignmentID, &t.LearnerID, &t.LearnerName, &t.AvatarOrColor,
			&t.RunID, &t.StartedAt, &t.CompletedAt, &t.UpdatedAt); err != nil {
			return AssignmentView{}, err
		}
		t.TotalQuestions = totalQuestions
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		return AssignmentView{}, err
	}

	for i := range targets {
		if targets[i].RunID != "" {
			metrics, err := countRunProgress(tx, targets[i].RunID)
			if err != nil {
				return AssignmentView{}, err
			}
			targets[i].Metrics = metrics
			targets[i].AnsweredCount = metrics.Answered
			targets[i].CorrectCount = metrics.Correct
			if metrics.Accuracy != nil {
				targets[i].Accuracy = *metrics.Accuracy
			}
		} else {
			targets[i].Metrics = learningMetrics{MetricVersion: 2}
		}
		targets[i].Status = computeAssignmentTargetStatus(
			row.withdrawn, row.dueAt, targets[i].RunID,
			targets[i].AnsweredCount, targets[i].TotalQuestions, targets[i].CompletedAt, now,
		)
	}

	return AssignmentView{
		ID:              row.id,
		Title:           row.title,
		PaperID:         row.paperID,
		CourseID:        row.courseID,
		CourseSectionID: row.courseSectionID,
		CollectionIDs:   row.collectionIDs,
		CollectionNames: row.collectionNames,
		DueAt:           row.dueAt,
		ExamMode:        row.examMode,
		Status:          computeAssignmentStatus(row.withdrawn, targets),
		Withdrawn:       row.withdrawn,
		WithdrawnAt:     row.withdrawnAt,
		TotalQuestions:  totalQuestions,
		CreatedAt:       row.createdAt,
		UpdatedAt:       row.updatedAt,
		Targets:         targets,
	}, nil
}

// countRunProgress 按统一 metrics 口径累计一次 run 的全部作答：
// answered 为完成进度（含 typing/different），客观分母只含 correct+assisted+incorrect+revealed。
func countRunProgress(tx *sql.Tx, runID string) (learningMetrics, error) {
	var metrics learningMetrics
	rows, err := tx.Query("SELECT body FROM practice_responses WHERE run_id=? ORDER BY position", runID)
	if err != nil {
		return metrics, err
	}
	defer rows.Close()
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return metrics, err
		}
		var resp practiceResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return metrics, err
		}
		metrics.add(resp.Feedback.Result)
	}
	if err := rows.Err(); err != nil {
		return metrics, err
	}
	metrics.recalc()
	return metrics, nil
}

// assignmentRequestIDConflictMessage 同键异 payload 与跨家庭同 ID 冲突共用同一文案，
// 不区分冲突来源、不回显原任务任何细节。
const assignmentRequestIDConflictMessage = "该 requestId 已用于不同的任务创建请求"

// autoGeneratedAssignmentTitle 复刻既有空标题规则（首个卡片库名，超 80 rune 截断）。
func autoGeneratedAssignmentTitle(collectionNames []string) string {
	title := "家庭练习"
	if len(collectionNames) > 0 {
		title = collectionNames[0] + " · 练习"
		if len(collectionNames) > 1 {
			title = collectionNames[0] + " 等 · 练习"
		}
	}
	if runes := []rune(title); len(runes) > 80 {
		title = string(runes[:80])
	}
	return title
}

func canonicalAssignmentDueAt(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if ts, ok := parseAssignmentDueAt(raw); ok {
		return ts.UTC().Format(time.RFC3339Nano)
	}
	return raw
}

// assignmentRequestDigestInput 是 requestId 幂等的规范化请求摘要输入。
// 无序集合（卡片库、学习档案）排序后比较；顺序敏感字段（手动卡片顺序）保留原序；
// counts 为 map（零值条目不入摘要，兼容客户端省略零题型与显式 0）；dueAt 按时刻规范化。
type assignmentRequestDigestInput struct {
	Title           string         `json:"title"`
	CourseSectionID string         `json:"courseSectionId"`
	CollectionIDs   []string       `json:"collectionIds"`
	DueAt           string         `json:"dueAt"`
	ExamMode        bool           `json:"examMode"`
	Scope           string         `json:"scope"`
	Selection       string         `json:"selection"`
	CardIDs         []string       `json:"cardIds"`
	Counts          map[string]int `json:"counts"`
	LearnerIDs      []string       `json:"learnerIds"`
}

func normalizedDigestIDList(ids []string, sortIDs bool) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strings.TrimSpace(id))
	}
	if sortIDs {
		sort.Strings(out)
	}
	return out
}

func assignmentRequestDigest(v assignmentRequestDigestInput) string {
	v.Title = strings.TrimSpace(v.Title)
	v.CourseSectionID = strings.TrimSpace(v.CourseSectionID)
	v.CollectionIDs = normalizedDigestIDList(v.CollectionIDs, true)
	v.DueAt = canonicalAssignmentDueAt(v.DueAt)
	v.CardIDs = normalizedDigestIDList(v.CardIDs, false)
	v.LearnerIDs = normalizedDigestIDList(v.LearnerIDs, true)
	counts := make(map[string]int, len(v.Counts))
	for mode, count := range v.Counts {
		if count != 0 {
			counts[mode] = count
		}
	}
	v.Counts = counts
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// assignmentDigestFromStored 从既有持久化行重构摘要，不新增列/表：
// assignments 行给出标题（有效标题）、册次、卡片库集合、截止、测验模式；
// assignment_targets 给出学习档案集合；practice_papers.body 的 Config 给出
// scope/selection/cardIds/counts。四者均为创建落盘字段，历史任务同样可重构。
func assignmentDigestFromStored(tx *sql.Tx, row assignmentRow) (string, error) {
	var paperRaw []byte
	if err := tx.QueryRow("SELECT body FROM practice_papers WHERE id=?", row.paperID).Scan(&paperRaw); err != nil {
		return "", err
	}
	var paper practicePaper
	if err := json.Unmarshal(paperRaw, &paper); err != nil {
		return "", err
	}
	rows, err := tx.Query("SELECT learner_id FROM assignment_targets WHERE assignment_id=? AND owner_id=? ORDER BY learner_id", row.id, row.ownerID)
	if err != nil {
		return "", err
	}
	learnerIDs := []string{}
	for rows.Next() {
		var lid string
		if err := rows.Scan(&lid); err != nil {
			rows.Close()
			return "", err
		}
		learnerIDs = append(learnerIDs, lid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()
	scope := paper.Config.Scope
	if scope == "" {
		scope = "all"
	}
	selection := paper.Config.Selection
	if selection == "" {
		selection = "random"
	}
	return assignmentRequestDigest(assignmentRequestDigestInput{
		Title:           row.title,
		CourseSectionID: row.courseSectionID,
		CollectionIDs:   row.collectionIDs,
		DueAt:           row.dueAt,
		ExamMode:        row.examMode,
		Scope:           scope,
		Selection:       selection,
		CardIDs:         paper.Config.CardIDs,
		Counts:          paper.Config.Counts,
		LearnerIDs:      learnerIDs,
	}), nil
}

func (s *store) createAssignment(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}
	if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
		http.Error(w, "学生模式不可创建家庭任务", 403)
		return
	}

	var input createAssignmentInput
	if readJSON(w, r, &input) != nil {
		writePracticeError(w, practiceIssue{400, "家庭任务参数无效"})
		return
	}
	input.Title = strings.TrimSpace(input.Title)
	input.CourseSectionID = strings.TrimSpace(input.CourseSectionID)
	input.DueAt = strings.TrimSpace(input.DueAt)
	if utf8.RuneCountInString(input.Title) > 80 {
		writePracticeError(w, practiceIssue{400, "任务名称最多 80 个字符"})
		return
	}
	if input.DueAt != "" {
		if _, ok := parseAssignmentDueAt(input.DueAt); !ok {
			writePracticeError(w, practiceIssue{400, "截止时间格式无效，请使用 RFC3339 时间"})
			return
		}
	}
	if input.Scope == "" {
		input.Scope = "all"
	}
	if input.Selection == "" {
		input.Selection = "random"
	}

	// 去重并校验 learnerIds
	learnerIDs := make([]string, 0, len(input.LearnerIDs))
	seenLearners := map[string]bool{}
	for _, lid := range input.LearnerIDs {
		lid = strings.TrimSpace(lid)
		if lid == "" || seenLearners[lid] {
			continue
		}
		seenLearners[lid] = true
		learnerIDs = append(learnerIDs, lid)
	}
	if len(learnerIDs) == 0 {
		writePracticeError(w, practiceIssue{400, "请至少选择一个学习档案"})
		return
	}
	// R10 多孩子限制：due/mistakes 需按单个孩子进度组卷，scope 非 all 时只允许一个 learner。
	// scope=all 可多孩子共卷。须在组卷前拒绝，避免静默用第一个孩子进度给多个孩子组卷。
	if input.Scope != "all" && len(learnerIDs) != 1 {
		writePracticeError(w, practiceIssue{400, "到期词和错题练习需分别为每个孩子布置"})
		return
	}

	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()

	tx, err := s.BeginTx(r.Context(), nil)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()

	// 校验所有学习档案属于当前家庭且未归档
	for _, lid := range learnerIDs {
		var archived int
		err := tx.QueryRow("SELECT archived FROM learners WHERE id=? AND user_id=?", lid, u.ID).Scan(&archived)
		if errors.Is(err, sql.ErrNoRows) {
			writePracticeError(w, practiceIssue{400, "所选学习档案不存在"})
			return
		}
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if archived != 0 {
			writePracticeError(w, practiceIssue{400, "不能给已归档的学习档案布置任务"})
			return
		}
	}

	// 解析教材册次与单元卡片库
	collections, err := loadPracticeRecords[Collection](tx, practiceRecordsQuery, u.ID, "collections")
	if err != nil {
		writePracticeError(w, err)
		return
	}
	activeCols := map[string]Collection{}
	for _, col := range collections {
		if !col.Deleted && !col.Archived {
			activeCols[col.ID] = col
		}
	}

	courseID := ""
	if input.CourseSectionID != "" {
		var sectionRaw []byte
		err := tx.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind='course_sections' AND id=?", u.ID, input.CourseSectionID).Scan(&sectionRaw)
		if errors.Is(err, sql.ErrNoRows) {
			writePracticeError(w, practiceIssue{400, "所选教材册次不存在"})
			return
		}
		if err != nil {
			writePracticeError(w, err)
			return
		}
		var section CourseSection
		if err := json.Unmarshal(sectionRaw, &section); err != nil || section.Deleted || section.Archived {
			writePracticeError(w, practiceIssue{400, "所选教材册次不可用"})
			return
		}
		courseID = section.CourseID
	}

	selectedColIDs := []string{}
	selectedColNames := []string{}
	seenCols := map[string]bool{}
	if len(input.CollectionIDs) > 0 {
		for _, cid := range input.CollectionIDs {
			cid = strings.TrimSpace(cid)
			if cid == "" || seenCols[cid] {
				continue
			}
			col, ok := activeCols[cid]
			if !ok {
				writePracticeError(w, practiceIssue{400, "所选单元卡片库不存在或已归档"})
				return
			}
			if input.CourseSectionID != "" && col.CourseSectionID != input.CourseSectionID {
				writePracticeError(w, practiceIssue{400, "所选卡片库不属于当前教材册次"})
				return
			}
			seenCols[cid] = true
			selectedColIDs = append(selectedColIDs, cid)
			selectedColNames = append(selectedColNames, col.Name)
		}
	} else if input.CourseSectionID != "" {
		// 按册次自动选取该册次下全部可用单元卡片库
		for _, col := range collections {
			if !col.Deleted && !col.Archived && col.CourseSectionID == input.CourseSectionID {
				selectedColIDs = append(selectedColIDs, col.ID)
				selectedColNames = append(selectedColNames, col.Name)
			}
		}
	}
	if len(selectedColIDs) == 0 {
		writePracticeError(w, practiceIssue{400, "请至少选择一个可用的单元卡片库"})
		return
	}
	requestedTitleEmpty := input.Title == ""
	if requestedTitleEmpty {
		input.Title = autoGeneratedAssignmentTitle(selectedColNames)
	}

	// requestId 幂等预查：必须在组卷（composePractice）之前、且在 owner/learners 归属与
	// 卡片库校验之后执行（均已在上方完成，本段仍处 writerMutex + 同一事务内，并发同键被序列化）。
	// 同键同摘要直接返回原任务（不因卡片此后被修改/删除而失败）；同键异摘要 409。
	// 空标题场景以重构出的有效标题比较：用既有任务落盘的卡片库名重建自动标题，避免把空标题误判异 payload，
	// 卡片库本身的差异仍由 CollectionIDs 摘要字段检出。未通过 pattern 的 requestId 沿旧语义忽略（随机 ID）。
	requestIDValid := input.RequestID != "" && practiceIDPattern.MatchString(input.RequestID)
	if requestIDValid {
		existing, err := loadAssignmentRow(tx, u.ID, input.RequestID)
		if err == nil {
			incomingTitle := input.Title
			if requestedTitleEmpty {
				incomingTitle = autoGeneratedAssignmentTitle(existing.collectionNames)
			}
			incomingDigest := assignmentRequestDigest(assignmentRequestDigestInput{
				Title:           incomingTitle,
				CourseSectionID: input.CourseSectionID,
				CollectionIDs:   selectedColIDs,
				DueAt:           input.DueAt,
				ExamMode:        input.ExamMode,
				Scope:           input.Scope,
				Selection:       input.Selection,
				CardIDs:         input.CardIDs,
				Counts:          input.Counts,
				LearnerIDs:      learnerIDs,
			})
			storedDigest, err := assignmentDigestFromStored(tx, existing)
			if err != nil {
				writePracticeError(w, err)
				return
			}
			if incomingDigest != storedDigest {
				writePracticeError(w, practiceIssue{409, assignmentRequestIDConflictMessage})
				return
			}
			view, err := buildAssignmentView(tx, existing, "", time.Now().UTC())
			if err != nil {
				writePracticeError(w, err)
				return
			}
			writeJSON(w, 200, view)
			return
		}
		var issue practiceIssue
		if !errors.As(err, &issue) || issue.status != 404 {
			writePracticeError(w, err)
			return
		}
		// owner 维度未命中（含他人同 ID）：不泄漏其存在性，按新请求继续；全局 PK 冲突在插入时映射为同一 409 文案。
	}

	cfg := practiceConfig{
		Title:         input.Title,
		CollectionIDs: selectedColIDs,
		Scope:         input.Scope,
		Selection:     input.Selection,
		CardIDs:       input.CardIDs,
		Counts:        input.Counts,
	}
	// due/mistakes 已保证单孩子，传入该孩子Id按其进度组卷；all 共卷不按个人进度过滤。
	var paper practicePaper
	if cfg.Scope != "all" {
		paper, _, err = composePractice(tx, u.ID, cfg, nil, learnerIDs[0])
	} else {
		paper, _, err = composePractice(tx, u.ID, cfg, nil)
	}
	if err != nil {
		writePracticeError(w, err)
		return
	}
	for i := range paper.Questions {
		paper.Questions[i].Tokens = buildPracticeTokens(paper.Questions[i])
	}
	paperBody, err := json.Marshal(paper)
	if err != nil {
		writePracticeError(w, err)
		return
	}

	// 幂等命中已在组卷前返回；此处仅决定新建任务的 ID（有效 requestId 仍兼任 assignmentID，
	// 与既有历史任务的键空间兼容），未带/无效 requestId 的旧客户端仍用随机 ID。
	assignmentID := randomID()
	if requestIDValid {
		assignmentID = input.RequestID
	}
	paperID := randomID()
	now := practiceTimestamp()
	if _, err := tx.Exec("INSERT INTO practice_papers(id,author_id,body) VALUES(?,?,?)", paperID, u.ID, string(paperBody)); err != nil {
		writePracticeError(w, err)
		return
	}

	colIDsJSON, _ := json.Marshal(selectedColIDs)
	colNamesJSON, _ := json.Marshal(selectedColNames)
	examModeInt := 0
	if input.ExamMode {
		examModeInt = 1
	}
	if _, err := tx.Exec(`INSERT INTO assignments(id,owner_id,paper_id,title,course_id,course_section_id,collection_ids,collection_names,due_at,exam_mode,withdrawn,withdrawn_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,0,'',?,?)`,
		assignmentID, u.ID, paperID, input.Title, courseID, input.CourseSectionID,
		string(colIDsJSON), string(colNamesJSON), input.DueAt, examModeInt, now, now); err != nil {
		// assignmentID 全局主键碰撞（他人已用同 requestId）与同键异 payload 共用同一 409 文案，不回显任何原任务细节。
		if requestIDValid && strings.Contains(err.Error(), "UNIQUE constraint failed") {
			writePracticeError(w, practiceIssue{409, assignmentRequestIDConflictMessage})
			return
		}
		writePracticeError(w, err)
		return
	}

	for _, lid := range learnerIDs {
		targetID := randomID()
		if _, err := tx.Exec(`INSERT INTO assignment_targets(id,assignment_id,owner_id,learner_id,run_id,started_at,completed_at,created_at,updated_at)
			VALUES(?,?,?,?,'','','',?,?)`,
			targetID, assignmentID, u.ID, lid, now, now); err != nil {
			writePracticeError(w, err)
			return
		}
	}

	row, err := loadAssignmentRow(tx, u.ID, assignmentID)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	view, err := buildAssignmentView(tx, row, "", time.Now().UTC())
	if err != nil {
		writePracticeError(w, err)
		return
	}
	if actor, ok := auditActorFromRequest(r); ok {
		changed := []string{"title", "paperId", "collectionIds", "learnerIds", "examMode"}
		if input.DueAt != "" {
			changed = append(changed, "dueAt")
		}
		if err := insertAuditLogTx(tx, auditEntry{
			Actor:         actor,
			Area:          "personal",
			Module:        "assignments",
			Action:        "create",
			TargetType:    "assignment",
			TargetID:      assignmentID,
			TargetLabel:   "家庭任务",
			Summary:       fmt.Sprintf("布置家庭任务（分派 %d 个学习档案，共 %d 题）", len(learnerIDs), view.TotalQuestions),
			ChangedFields: changed,
			Details: map[string]any{
				"paperId":         paperID,
				"questionCount":   view.TotalQuestions,
				"targetCount":     len(learnerIDs),
				"learnerIds":      limitedIDList(learnerIDs, 50),
				"collectionCount": len(selectedColIDs),
				"examMode":        input.ExamMode,
				"hasDueAt":        input.DueAt != "",
				"scope":           input.Scope,
				"selection":       input.Selection,
			},
		}); err != nil {
			writePracticeError(w, err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writePracticeError(w, err)
		return
	}
	writeJSON(w, 201, view)
}

func (s *store) listAssignments(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}
	isStudent := normalizeSessionMode(u.SessionMode) == sessionModeStudent
	filterLearnerID := strings.TrimSpace(r.URL.Query().Get("learnerId"))
	filterStatus := strings.TrimSpace(r.URL.Query().Get("status"))

	if isStudent {
		active, err := s.resolveActiveLearner(u)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if filterLearnerID != "" && filterLearnerID != active.ID {
			http.Error(w, "学生模式仅可查看当前学习档案的任务", 403)
			return
		}
		filterLearnerID = active.ID
	}

	tx, err := s.BeginTx(r.Context(), nil)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()

	query := `SELECT a.id,a.owner_id,a.paper_id,a.title,a.course_id,a.course_section_id,a.collection_ids,a.collection_names,a.due_at,a.exam_mode,a.withdrawn,a.withdrawn_at,a.created_at,a.updated_at
		FROM assignments a`
	args := []any{u.ID}
	if filterLearnerID != "" {
		query += ` JOIN assignment_targets t ON t.assignment_id = a.id WHERE a.owner_id=? AND t.learner_id=?`
		args = append(args, filterLearnerID)
	} else {
		query += ` WHERE a.owner_id=?`
	}
	query += ` ORDER BY a.created_at DESC, a.id DESC`

	rows, err := tx.Query(query, args...)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	var list []assignmentRow
	for rows.Next() {
		var row assignmentRow
		var colIDsRaw, colNamesRaw string
		var withdrawn, examMode int
		if err := rows.Scan(&row.id, &row.ownerID, &row.paperID, &row.title, &row.courseID, &row.courseSectionID,
			&colIDsRaw, &colNamesRaw, &row.dueAt, &examMode, &withdrawn, &row.withdrawnAt, &row.createdAt, &row.updatedAt); err != nil {
			rows.Close()
			writePracticeError(w, err)
			return
		}
		row.examMode = examMode != 0
		row.withdrawn = withdrawn != 0
		_ = json.Unmarshal([]byte(colIDsRaw), &row.collectionIDs)
		_ = json.Unmarshal([]byte(colNamesRaw), &row.collectionNames)
		if row.collectionIDs == nil {
			row.collectionIDs = []string{}
		}
		if row.collectionNames == nil {
			row.collectionNames = []string{}
		}
		list = append(list, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		writePracticeError(w, err)
		return
	}

	now := time.Now().UTC()
	items := []AssignmentView{}
	for _, row := range list {
		targetFilter := ""
		if isStudent {
			targetFilter = filterLearnerID
		}
		view, err := buildAssignmentView(tx, row, targetFilter, now)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if filterStatus != "" && view.Status != filterStatus {
			continue
		}
		items = append(items, view)
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *store) getAssignment(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}
	isStudent := normalizeSessionMode(u.SessionMode) == sessionModeStudent
	targetFilter := ""
	if isStudent {
		active, err := s.resolveActiveLearner(u)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		targetFilter = active.ID
	}

	tx, err := s.BeginTx(r.Context(), nil)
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
	view, err := buildAssignmentView(tx, row, targetFilter, time.Now().UTC())
	if err != nil {
		writePracticeError(w, err)
		return
	}
	if isStudent && len(view.Targets) == 0 {
		http.Error(w, "无权查看其他学习档案的任务", 403)
		return
	}
	writeJSON(w, 200, view)
}

func (s *store) withdrawAssignment(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		writePracticeError(w, practiceIssue{401, "请先登录"})
		return
	}
	if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
		http.Error(w, "学生模式不可撤回家庭任务", 403)
		return
	}

	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()

	tx, err := s.BeginTx(r.Context(), nil)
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
	nowTime := time.Now().UTC()
	now := practiceTimestamp()
	if !row.withdrawn {
		currentView, err := buildAssignmentView(tx, row, "", nowTime)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		if currentView.Status == assignmentStatusInProgress || currentView.Status == assignmentStatusCompleted {
			writePracticeError(w, practiceIssue{409, "进行中或已完成的任务不可撤回"})
			return
		}
		if _, err := tx.Exec("UPDATE assignments SET withdrawn=1, withdrawn_at=?, updated_at=? WHERE id=? AND owner_id=?",
			now, now, row.id, u.ID); err != nil {
			writePracticeError(w, err)
			return
		}
		row.withdrawn = true
		row.withdrawnAt = now
		row.updatedAt = now
		if actor, ok := auditActorFromRequest(r); ok {
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor,
				Area:          "personal",
				Module:        "assignments",
				Action:        "withdraw",
				TargetType:    "assignment",
				TargetID:      row.id,
				TargetLabel:   "家庭任务",
				Summary:       "撤回家庭任务",
				ChangedFields: []string{"withdrawn"},
				Details: map[string]any{
					"changes": map[string]auditFieldChange{
						"withdrawn": {From: false, To: true},
					},
				},
			}); err != nil {
				writePracticeError(w, err)
				return
			}
		}
	}
	view, err := buildAssignmentView(tx, row, "", nowTime)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writePracticeError(w, err)
		return
	}
	writeJSON(w, 200, view)
}

func (s *store) startAssignment(w http.ResponseWriter, r *http.Request) {
	owner, learnerID, err := s.resolvePracticeIdentity(r)
	if err != nil {
		writePracticeError(w, err)
		return
	}

	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()

	tx, err := s.BeginTx(r.Context(), nil)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()

	row, err := loadAssignmentRow(tx, owner, r.PathValue("id"))
	if err != nil {
		writePracticeError(w, err)
		return
	}
	if row.withdrawn {
		writePracticeError(w, practiceIssue{409, "该任务已被家长撤回，无法继续作答"})
		return
	}

	var targetID, runID string
	err = tx.QueryRow("SELECT id, run_id FROM assignment_targets WHERE assignment_id=? AND learner_id=?", row.id, learnerID).
		Scan(&targetID, &runID)
	if errors.Is(err, sql.ErrNoRows) {
		writePracticeError(w, practiceIssue{403, "当前学习档案未被分派此任务"})
		return
	}
	if err != nil {
		writePracticeError(w, err)
		return
	}

	if runID == "" {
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
		positions := make([]int, len(paper.Questions))
		for i := range paper.Questions {
			positions[i] = i
		}
		runID = randomID()
		if err := insertPracticeRun(tx, runID, row.paperID, learnerID, "", positions); err != nil {
			writePracticeError(w, err)
			return
		}
		now := practiceTimestamp()
		if _, err := tx.Exec("UPDATE assignment_targets SET run_id=?, started_at=?, updated_at=? WHERE id=?",
			runID, now, now, targetID); err != nil {
			writePracticeError(w, err)
			return
		}
	}

	run, err := readPracticeRun(tx, learnerID, runID)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	view, err := buildAssignmentView(tx, row, learnerID, time.Now().UTC())
	if err != nil {
		writePracticeError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		writePracticeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"assignment": view,
		"run":        run.view(),
	})
}
