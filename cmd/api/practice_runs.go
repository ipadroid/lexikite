package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type practicePrompt struct {
	Mode string `json:"mode"`
	// AnswerKind 为附加字段（不入冻结试卷结构）：前端据此决定单行/多行输入，缺失时按单行处理，不得泄露听写答案。
	AnswerKind string `json:"answerKind,omitempty"`
	// CardID 为附加字段（旧客户端忽略）：前端据此在题卡右上角渲染当前题的收藏星形，缺失时不渲染。
	CardID     string `json:"cardId,omitempty"`
	Heading    string   `json:"heading"`
	Detail     string   `json:"detail,omitempty"`
	Emoji      string   `json:"emoji,omitempty"`
	AudioText  string   `json:"audioText,omitempty"`
	IPA        string   `json:"ipa,omitempty"`
	Tokens     []string `json:"tokens,omitempty"`
	Hint       string   `json:"hint,omitempty"`
}

type practiceFeedback struct {
	Result       string   `json:"result"`
	Reference    string   `json:"reference"`
	Alternatives []string `json:"alternatives,omitempty"`
	English      string   `json:"english"`
}

type practiceResponse struct {
	AttemptID string                `json:"attemptId,omitempty"`
	Attempt   string                `json:"answer"`
	Feedback  practiceFeedback      `json:"feedback"`
	Grading   *practiceGradingState `json:"grading,omitempty"`
}

type practiceGradingState struct {
	Hint     bool `json:"hint"`
	Revealed bool `json:"revealed"`
}

func (saved practiceResponse) matchesSubmission(question practicePaperQuestion, attempt Attempt, version int) bool {
	if saved.Attempt != attempt.Answer {
		return false
	}
	if saved.Grading != nil {
		return *saved.Grading == (practiceGradingState{Hint: attempt.Hint, Revealed: attempt.Revealed})
	}
	// Older responses only recorded the answer and the result. Use the paper
	// snapshot (frozen grading version) to check that the submitted grading state reproduces that result.
	if question.Mode == "typing" {
		return !attempt.Hint && !attempt.Revealed && saved.Feedback.Result == "completed"
	}
	result, err := gradeVersion(question.Card, attempt, version)
	return err == nil && result == saved.Feedback.Result
}

type practiceRun struct {
	id, authorID, paperID, retryOf, updatedAt string
	paper                                     practicePaper
	positions                                 []int
	answers                                   []practiceResponse
}

type practiceRunSummary struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	CollectionName string `json:"collectionName"`
	UpdatedAt      string `json:"updatedAt"`
	Total          int    `json:"total"`
	Answered       int    `json:"answered"`
	RetryOf        string `json:"retryOf,omitempty"`
}

type practiceScore struct {
	Mode    string `json:"mode"`
	Total   int    `json:"total"`
	Correct int    `json:"correct"`
}

type practiceReview struct {
	Position int              `json:"position"`
	Mode     string           `json:"mode"`
	Answer   string           `json:"answer"`
	Feedback practiceFeedback `json:"feedback"`
}

type practiceRunView struct {
	practiceRunSummary
	Question *practicePrompt  `json:"question,omitempty"`
	Scores   []practiceScore  `json:"scores,omitempty"`
	Review   []practiceReview `json:"review,omitempty"`
	Retry    int              `json:"retry"`
	// Metrics 为统一口径（metricVersion=2）：typing/different 不入客观正确率分母。
	Metrics learningMetrics `json:"metrics"`
}

func buildPracticePrompt(question practicePaperQuestion) practicePrompt {
	card, mode := question.Card, question.Mode
	prompt := practicePrompt{Mode: mode, AnswerKind: card.Type, CardID: card.ID, Heading: card.Meaning, Emoji: card.Emoji, Tokens: question.Tokens}
	letter := string([]rune(card.Word)[0])
	prompt.Hint = fmt.Sprintf("开头是 “%s”，共 %d 个词。", letter, len(strings.Fields(card.Word)))
	switch mode {
	case "en-to-zh":
		prompt.Heading, prompt.Emoji, prompt.AudioText = card.Word, "✏️", card.Word
		for _, sense := range chineseAnswersV2(card)[1:] {
			if sense = strings.TrimSpace(sense); sense != "" {
				prompt.Hint = fmt.Sprintf("中文参考答案开头是 “%c”。", []rune(sense)[0])
				return prompt
			}
		}
		prompt.Hint = fmt.Sprintf("中文参考答案开头是 “%c”。", []rune(strings.TrimSpace(card.Meaning))[0])
	case "dictation":
		prompt.Heading, prompt.Emoji, prompt.AudioText = "听录音，写出英文", "🎧", card.Word
	case "cloze":
		prompt.Heading, prompt.Detail = practiceCloze(card), card.Translation
		if prompt.Detail == "" {
			prompt.Detail = card.Meaning
		}
	case "word-order":
		prompt.Detail = "点击字母拼出单词，点击已选字母可放回。"
		prompt.Hint = fmt.Sprintf("开头是 “%s”，共 %d 个字母。", letter, len([]rune(card.Word)))
	case "typing":
		return practicePrompt{Mode: mode, AnswerKind: card.Type, CardID: card.ID, Heading: card.Word, Detail: card.Meaning, IPA: card.IPA, AudioText: card.Word}
	}
	return prompt
}

func feedbackForPractice(question practicePaperQuestion, result string) practiceFeedback {
	feedback := practiceFeedback{Result: result, Reference: question.Card.Word, Alternatives: question.Card.Answers, English: question.Card.Word}
	if question.Mode == "en-to-zh" {
		feedback.Reference, feedback.Alternatives = question.Card.Meaning, nil
	}
	return feedback
}

func readPracticeRun(tx *sql.Tx, learner, id string) (practiceRun, error) {
	run := practiceRun{id: id}
	var paper, positions []byte
	err := tx.QueryRow(`SELECT p.id,p.author_id,p.body,r.positions,r.retry_of,r.updated_at
FROM practice_runs r JOIN practice_papers p ON p.id=r.paper_id WHERE r.id=? AND r.learner_id=?`, id, learner).
		Scan(&run.paperID, &run.authorID, &paper, &positions, &run.retryOf, &run.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return run, practiceIssue{404, "练习任务不存在"}
	}
	if err != nil {
		return run, err
	}
	if err := json.Unmarshal(paper, &run.paper); err != nil {
		return run, err
	}
	if err := json.Unmarshal(positions, &run.positions); err != nil {
		return run, err
	}
	for _, position := range run.positions {
		if position < 0 || position >= len(run.paper.Questions) {
			return run, errors.New("invalid practice question position")
		}
	}
	rows, err := tx.Query("SELECT position,body FROM practice_responses WHERE run_id=? ORDER BY position", id)
	if err != nil {
		return run, err
	}
	defer rows.Close()
	for rows.Next() {
		var position int
		var body []byte
		if err := rows.Scan(&position, &body); err != nil {
			return run, err
		}
		if position != len(run.answers) || position >= len(run.positions) {
			return run, errors.New("invalid practice response order")
		}
		var answer practiceResponse
		if err := json.Unmarshal(body, &answer); err != nil {
			return run, err
		}
		run.answers = append(run.answers, answer)
	}
	return run, rows.Err()
}

func (run practiceRun) view() practiceRunView {
	view := practiceRunView{practiceRunSummary: practiceRunSummary{ID: run.id, Title: run.paper.Config.Title,
		CollectionName: run.paper.CollectionName, UpdatedAt: run.updatedAt, Total: len(run.positions), Answered: len(run.answers), RetryOf: run.retryOf}}
	var metrics learningMetrics
	for _, answer := range run.answers {
		metrics.add(answer.Feedback.Result)
	}
	metrics.recalc()
	view.Metrics = metrics
	if len(run.answers) < len(run.positions) {
		prompt := buildPracticePrompt(run.paper.Questions[run.positions[len(run.answers)]])
		view.Question = &prompt
		return view
	}
	scores := map[string]practiceScore{}
	for i, answer := range run.answers {
		question := run.paper.Questions[run.positions[i]]
		score := scores[question.Mode]
		score.Mode = question.Mode
		score.Total++
		// typing(completed) 只计进度不计正确；different 待核对仍可重练。
		if answer.Feedback.Result == "correct" {
			score.Correct++
		} else if answer.Feedback.Result != "completed" {
			view.Retry++
		}
		scores[question.Mode] = score
		view.Review = append(view.Review, practiceReview{i, question.Mode, answer.Attempt, answer.Feedback})
	}
	for _, mode := range practiceModes {
		if score, exists := scores[mode]; exists {
			view.Scores = append(view.Scores, score)
		}
	}
	return view
}

func practiceTimestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }

func insertPracticeRun(tx *sql.Tx, id, paperID, learner, retryOf string, positions []int) error {
	body, err := json.Marshal(positions)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO practice_runs(id,paper_id,learner_id,positions,retry_of,updated_at) VALUES(?,?,?,?,?,?)",
		id, paperID, learner, string(body), retryOf, practiceTimestamp())
	return err
}

func (s *store) practiceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/practice-papers/preview", s.previewPractice)
	mux.HandleFunc("POST /api/practice-papers", s.createPractice)
	mux.HandleFunc("GET /api/practice-runs", s.listPracticeRuns)
	mux.HandleFunc("GET /api/practice-runs/{id}", s.getPracticeRun)
	mux.HandleFunc("POST /api/practice-runs/{id}/answers", s.answerPractice)
	mux.HandleFunc("POST /api/practice-runs/{id}/retry", s.retryPractice)
}

// resolvePracticeIdentity 返回当前家庭账号 ID 与已校验归属的当前学习档案 ID。
func (s *store) resolvePracticeIdentity(r *http.Request) (string, string, error) {
	u := currentUser(r)
	if u == nil {
		return "", "", practiceIssue{401, "请先登录"}
	}
	active, err := s.resolveActiveLearner(u)
	if err != nil {
		return "", "", err
	}
	if active.UserID != u.ID {
		return "", "", practiceIssue{403, "学习档案不属于当前家庭"}
	}
	return u.ID, active.ID, nil
}

// Response bytes are sent after the transaction completes, so a retry can
// safely recover the same saved answer or newly created run.
func (s *store) practiceTransaction(w http.ResponseWriter, r *http.Request, status int, action func(*sql.Tx, string, string) (any, error)) {
	owner, learnerID, err := s.resolvePracticeIdentity(r)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	tx, err := s.BeginTx(r.Context(), nil)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer tx.Rollback()
	body, err := action(tx, owner, learnerID)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		writePracticeError(w, err)
		return
	}
	writeJSON(w, status, body)
}

func (s *store) createPractice(w http.ResponseWriter, r *http.Request) {
	var input practiceCreateInput
	if readJSON(w, r, &input) != nil || len(input.Questions) == 0 || len(input.Questions) > practiceQuestionLimit ||
		len(input.PreviewHash) != 64 || !practiceIDPattern.MatchString(input.RequestID) {
		writePracticeError(w, practiceIssue{400, "请先预览题目，再开始练习"})
		return
	}
	s.practiceTransaction(w, r, 201, func(tx *sql.Tx, owner, learnerID string) (any, error) {
		existing, err := readPracticeRun(tx, learnerID, input.RequestID)
		if err == nil {
			if existing.paper.PreviewHash != input.PreviewHash || existing.retryOf != "" {
				return nil, practiceIssue{409, "该请求已用于另一套练习"}
			}
			return existing.view(), nil
		}
		var issue practiceIssue
		if !errors.As(err, &issue) || issue.status != 404 {
			return nil, err
		}
		paper, _, err := composePractice(tx, owner, input.Config, input.Questions, learnerID)
		if err != nil {
			return nil, err
		}
		if paper.PreviewHash != input.PreviewHash {
			return nil, practiceIssue{409, "卡片内容已变化，请重新组卷预览"}
		}
		positions := make([]int, len(paper.Questions))
		for i := range paper.Questions {
			positions[i] = i
			paper.Questions[i].Tokens = buildPracticeTokens(paper.Questions[i])
		}
		body, err := json.Marshal(paper)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec("INSERT INTO practice_papers(id,author_id,body) VALUES(?,?,?)", input.RequestID, owner, string(body)); err != nil {
			// requestId 全局主键碰撞（含他人已用同 ID、并发双提交落败方）：与同键异 payload
			// 共用同一 409 文案，不回显任何原练习细节（与 assignments 创建口径一致）。
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return nil, practiceIssue{409, "该请求已用于另一套练习"}
			}
			return nil, err
		}
		if err = insertPracticeRun(tx, input.RequestID, input.RequestID, learnerID, "", positions); err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return nil, practiceIssue{409, "该请求已用于另一套练习"}
			}
			return nil, err
		}
		if actor, ok := auditActorFromRequest(r); ok {
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor.withLearner(learnerID),
				Area:          "personal",
				Module:        "papers",
				Action:        "create",
				TargetType:    "paper",
				TargetID:      input.RequestID,
				TargetLabel:   "练习卷",
				Summary:       fmt.Sprintf("创建练习卷（共 %d 题）", len(paper.Questions)),
				ChangedFields: []string{"title", "scope", "selection", "questions"},
				Details: map[string]any{
					"questionCount": len(paper.Questions),
					"scope":         paper.Config.Scope,
					"selection":     paper.Config.Selection,
					"collectionId":  paper.Config.CollectionID,
				},
			}); err != nil {
				return nil, err
			}
		}
		run, err := readPracticeRun(tx, learnerID, input.RequestID)
		if err != nil {
			return nil, err
		}
		return run.view(), nil
	})
}

func (s *store) listPracticeRuns(w http.ResponseWriter, r *http.Request) {
	offset := 0
	if q := r.URL.Query().Get("offset"); q != "" {
		var err error
		offset, err = strconv.Atoi(q)
		if err != nil || offset < 0 || offset > 1_000_000 {
			writePracticeError(w, practiceIssue{400, "练习列表页码无效"})
			return
		}
	}
	_, learnerID, err := s.resolvePracticeIdentity(r)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	rows, err := s.QueryContext(r.Context(), `SELECT r.id,json_extract(p.body,'$.config.title'),json_extract(p.body,'$.collectionName'),
 r.updated_at,json_array_length(r.positions),(SELECT count(*) FROM practice_responses a WHERE a.run_id=r.id),r.retry_of
 FROM practice_runs r JOIN practice_papers p ON p.id=r.paper_id WHERE r.learner_id=?
 ORDER BY r.updated_at DESC,r.id LIMIT 21 OFFSET ?`, learnerID, offset)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	defer rows.Close()
	items := []practiceRunSummary{}
	for rows.Next() {
		var item practiceRunSummary
		if err := rows.Scan(&item.ID, &item.Title, &item.CollectionName, &item.UpdatedAt, &item.Total, &item.Answered, &item.RetryOf); err != nil {
			writePracticeError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writePracticeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items[:min(len(items), 20)], "more": len(items) == 21})
}

func (s *store) getPracticeRun(w http.ResponseWriter, r *http.Request) {
	s.practiceTransaction(w, r, 200, func(tx *sql.Tx, owner, learnerID string) (any, error) {
		run, err := readPracticeRun(tx, learnerID, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return run.view(), nil
	})
}

type practiceAnswerInput struct {
	Position   *int   `json:"position"`
	Answer     string `json:"answer"`
	Hint       bool   `json:"hint"`
	Revealed   bool   `json:"revealed"`
	Replays    int    `json:"replays"`
	DurationMS int64  `json:"durationMs"`
}

func (s *store) answerPractice(w http.ResponseWriter, r *http.Request) {
	var input practiceAnswerInput
	if readJSON(w, r, &input) != nil || input.Position == nil || *input.Position < 0 ||
		len(input.Answer) > 2000 || input.Replays < 0 || input.DurationMS < 0 {
		writePracticeError(w, practiceIssue{400, "答题内容无效"})
		return
	}
	s.practiceTransaction(w, r, 200, func(tx *sql.Tx, owner, learner string) (any, error) {
		run, err := readPracticeRun(tx, learner, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if err := ensureAssignmentRunActive(tx, run.id, run.retryOf, input.Revealed, input.Hint); err != nil {
			return nil, err
		}
		position := *input.Position
		if position > len(run.answers) || position >= len(run.positions) {
			return nil, practiceIssue{409, "答题进度已更新，请返回任务列表后继续"}
		}
		question := run.paper.Questions[run.positions[position]]
		gradingVersion := run.paper.gradingRuleVersion()
		if gradingVersion != gradingRuleVersionV1 && gradingVersion != gradingRuleVersionV2 {
			return nil, practiceIssue{422, "不支持的判分规则版本"}
		}
		attempt := Attempt{CardID: question.Card.ID, Mode: question.Mode, Answer: input.Answer,
			Hint: input.Hint, Revealed: input.Revealed, Replays: input.Replays, DurationMS: input.DurationMS, RuleVersion: gradingVersion}
		if position < len(run.answers) {
			saved := run.answers[position]
			if !saved.matchesSubmission(question, attempt, gradingVersion) {
				return nil, practiceIssue{409, "这道题已提交，无法更改答案或答题状态。请返回任务列表后继续"}
			}
			return map[string]any{"feedback": saved.Feedback, "run": run.view()}, nil
		}
		if !input.Revealed && strings.TrimSpace(input.Answer) == "" {
			return nil, practiceIssue{400, "答题内容无效"}
		}
		if question.Mode == "typing" {
			normalize := func(value string) string { return strings.ToLower(strings.ReplaceAll(value, "’", "'")) }
			if input.Hint || input.Revealed || normalize(input.Answer) != normalize(question.Card.Word) {
				return nil, practiceIssue{400, "请正确输入单词后再继续"}
			}
			attempt.Result = "completed"
		} else {
			attempt.ID, attempt.LearnerID, attempt.CreatedAt, attempt.RuleVersion = randomID(), learner, practiceTimestamp(), gradingVersion
			if err := validateAttempt(attempt); err != nil {
				return nil, practiceIssue{400, err.Error()}
			}
			result, err := gradeVersion(question.Card, attempt, gradingVersion)
			if err != nil {
				return nil, practiceIssue{422, "不支持的判分规则版本"}
			}
			attempt.Result = result
			// 仅当试卷所属家庭与当前家庭一致时，将作答记录写入该家庭的 attempts 表（并标记当前学习档案 ID）。
			// R13 双写与练习响应/运行状态同事务（practiceTransaction），失败整笔回滚。
			if run.authorID == owner {
				if _, _, err := insertAttemptTx(r.Context(), tx, owner, attempt); err != nil {
					return nil, err
				}
			}
		}
		answer := practiceResponse{AttemptID: attempt.ID, Attempt: input.Answer, Feedback: feedbackForPractice(question, attempt.Result),
			Grading: &practiceGradingState{Hint: input.Hint, Revealed: input.Revealed}}
		body, err := json.Marshal(answer)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec("INSERT INTO practice_responses(run_id,position,body) VALUES(?,?,?)", run.id, position, string(body)); err != nil {
			return nil, err
		}
		run.updatedAt = practiceTimestamp()
		if _, err = tx.Exec("UPDATE practice_runs SET updated_at=? WHERE id=?", run.updatedAt, run.id); err != nil {
			return nil, err
		}
		run.answers = append(run.answers, answer)
		if run.retryOf == "" && len(run.answers) >= len(run.positions) {
			if err := markAssignmentTargetCompleted(tx, run.id, run.updatedAt); err != nil {
				return nil, err
			}
		}
		return map[string]any{"feedback": answer.Feedback, "run": run.view()}, nil
	})
}

func (s *store) retryPractice(w http.ResponseWriter, r *http.Request) {
	var input struct {
		RequestID string `json:"requestId"`
	}
	if readJSON(w, r, &input) != nil || !practiceIDPattern.MatchString(input.RequestID) {
		writePracticeError(w, practiceIssue{400, "重练请求无效"})
		return
	}
	s.practiceTransaction(w, r, 201, func(tx *sql.Tx, owner, learner string) (any, error) {
		original, err := readPracticeRun(tx, learner, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if err := ensureAssignmentRunActive(tx, original.id, original.retryOf, false, false); err != nil {
			return nil, err
		}
		if len(original.answers) < len(original.positions) {
			return nil, practiceIssue{409, "请先完成本套练习"}
		}
		var positions []int
		for i, answer := range original.answers {
			if answer.Feedback.Result != "correct" && answer.Feedback.Result != "completed" {
				positions = append(positions, original.positions[i])
			}
		}
		if len(positions) == 0 {
			return nil, practiceIssue{400, "这套练习没有需要重练的题目"}
		}
		run, err := readPracticeRun(tx, learner, input.RequestID)
		if err != nil {
			var issue practiceIssue
			if !errors.As(err, &issue) || issue.status != 404 {
				return nil, err
			}
			if err = insertPracticeRun(tx, input.RequestID, original.paperID, learner, original.id, positions); err != nil {
				// 同创建入口：他人已用同 requestId 时全局主键碰撞映射为同一 409 文案，不泄漏其细节。
				if strings.Contains(err.Error(), "UNIQUE constraint failed") {
					return nil, practiceIssue{409, "该请求已用于另一套练习"}
				}
				return nil, err
			}
			run, err = readPracticeRun(tx, learner, input.RequestID)
			if err != nil {
				return nil, err
			}
		}
		if run.retryOf != original.id || run.paperID != original.paperID {
			return nil, practiceIssue{409, "该请求已用于另一套练习"}
		}
		return run.view(), nil
	})
}
