package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const practiceQuestionLimit = 50

var practiceModes = []string{"translate", "en-to-zh", "dictation", "cloze", "order", "word-order", "typing"}
var practiceModeLabels = map[string]string{
	"translate": "中译英", "en-to-zh": "英译中", "dictation": "听写", "cloze": "句子填空",
	"order": "句子排序", "word-order": "单词排序", "typing": "打字拼写",
}
var practiceIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{16,100}$")
var practiceTypingWord = regexp.MustCompile("^[A-Za-z]+(?:['’-][A-Za-z]+)*$")

type practiceConfig struct {
	Title         string         `json:"title"`
	CollectionID  string         `json:"collectionId"`
	CollectionIDs []string       `json:"collectionIds,omitempty"`
	Scope         string         `json:"scope"`
	Selection     string         `json:"selection"`
	CardIDs       []string       `json:"cardIds,omitempty"`
	Counts        map[string]int `json:"counts"`
}

type practicePick struct {
	CardID string `json:"cardId"`
	Mode   string `json:"mode"`
}

type practicePaperQuestion struct {
	Card   Card     `json:"card"`
	Mode   string   `json:"mode"`
	Tokens []string `json:"tokens,omitempty"`
}

type practicePaper struct {
	Config         practiceConfig          `json:"config"`
	CollectionName string                  `json:"collectionName"`
	Questions      []practicePaperQuestion `json:"questions"`
	PreviewHash    string                  `json:"previewHash"`
	// GradingRuleVersion 组卷时冻结的判分版本；旧试卷缺字段（0）按 V1 解读。
	GradingRuleVersion int `json:"gradingRuleVersion,omitempty"`
}

// gradingRuleVersion 返回试卷冻结版本；旧试卷无字段时默认为 1。
func (paper practicePaper) gradingRuleVersion() int {
	if paper.GradingRuleVersion == 0 {
		return gradingRuleVersionV1
	}
	return paper.GradingRuleVersion
}

type practiceCreateInput struct {
	Config      practiceConfig `json:"config"`
	Questions   []practicePick `json:"questions"`
	PreviewHash string         `json:"previewHash"`
	RequestID   string         `json:"requestId"`
}

type practiceIssue struct {
	status int
	text   string
}

func (issue practiceIssue) Error() string { return issue.text }

func writePracticeError(w http.ResponseWriter, err error) {
	var issue practiceIssue
	if errors.As(err, &issue) {
		http.Error(w, issue.text, issue.status)
		return
	}
	http.Error(w, "暂时无法操作练习任务，请重试", http.StatusInternalServerError)
}

func validatePracticeConfig(config *practiceConfig) error {
	config.Title = strings.TrimSpace(config.Title)
	if config.Title == "" || utf8.RuneCountInString(config.Title) > 80 {
		return practiceIssue{400, "任务名称须为 1–80 个字符"}
	}
	if config.Scope != "all" && config.Scope != "due" && config.Scope != "mistakes" {
		return practiceIssue{400, "请选择有效的出题范围"}
	}
	if config.Selection == "manual" {
		if len(config.CardIDs) == 0 || len(config.CardIDs) > practiceQuestionLimit {
			return practiceIssue{400, "请勾选 1–50 张卡片"}
		}
		seen := map[string]bool{}
		for _, id := range config.CardIDs {
			if id == "" || len(id) > 100 || seen[id] {
				return practiceIssue{400, "卡片选择无效"}
			}
			seen[id] = true
		}
	} else if config.Selection != "random" || len(config.CardIDs) != 0 {
		return practiceIssue{400, "请选择有效的选题方式"}
	}
	total := 0
	for mode, count := range config.Counts {
		if practiceModeLabels[mode] == "" || count < 0 || count > practiceQuestionLimit {
			return practiceIssue{400, "请填写有效的题型和题数"}
		}
		total += count
	}
	if total < 1 || total > practiceQuestionLimit {
		return practiceIssue{400, "每套题须包含 1–50 道题"}
	}
	return nil
}

const practiceRecordsQuery = "SELECT body FROM user_records WHERE owner=? AND kind=?"

func loadPracticeRecords[T any](tx *sql.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []T
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var record T
		if err := json.Unmarshal(body, &record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

type practicePair struct{ cardID, mode string }

func practiceCloze(card Card) string {
	if card.Type != "word" || card.Example == "" {
		return ""
	}
	pattern := regexp.MustCompile("(?i)\\b" + regexp.QuoteMeta(card.Word) + "\\b")
	if !pattern.MatchString(card.Example) {
		return ""
	}
	return pattern.ReplaceAllString(card.Example, "_____")
}

func eligiblePracticeCard(card Card, mode string) bool {
	if card.Deleted || strings.TrimSpace(card.Word) == "" {
		return false
	}
	switch mode {
	case "order":
		return card.Type == "sentence"
	case "cloze":
		return practiceCloze(card) != ""
	case "typing":
		return card.Type == "word" && utf8.RuneCountInString(card.Word) <= 60 && practiceTypingWord.MatchString(card.Word)
	default:
		return validateAttemptCard(card, Attempt{Mode: mode}) == nil
	}
}

func practiceCandidates(tx *sql.Tx, owner string, config practiceConfig, learnerIDs ...string) (string, map[string]Card, map[string][]string, error) {
	groups, err := loadPracticeRecords[Collection](tx, practiceRecordsQuery, owner, "collections")
	if err != nil {
		return "", nil, nil, err
	}
	active := map[string]string{}
	for _, group := range groups {
		if !group.Deleted && !group.Archived {
			active[group.ID] = group.Name
		}
	}
	selectedCollections := map[string]bool{}
	var name string
	if len(config.CollectionIDs) > 0 {
		var names []string
		for _, cid := range config.CollectionIDs {
			cid = strings.TrimSpace(cid)
			if cid == "" || selectedCollections[cid] {
				continue
			}
			colName := active[cid]
			if colName == "" {
				return "", nil, nil, practiceIssue{400, "请选择可用的卡片库"}
			}
			selectedCollections[cid] = true
			names = append(names, colName)
		}
		if len(selectedCollections) == 0 {
			return "", nil, nil, practiceIssue{400, "请选择可用的卡片库"}
		}
		name = strings.Join(names, "、")
	} else {
		name = active[config.CollectionID]
		switch config.CollectionID {
		case "all":
			name = "全部卡片库"
		case "unassigned":
			name = "未分组"
		}
		if name == "" {
			return "", nil, nil, practiceIssue{400, "请选择可用的卡片库"}
		}
	}
	cardQuery := practiceRecordsQuery
	var selectedFilter string
	var selectedArgs []any
	selected := make(map[string]bool, len(config.CardIDs))
	if config.Selection == "manual" {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(config.CardIDs)), ",")
		selectedFilter = " IN (" + placeholders + ")"
		cardQuery += " AND id" + selectedFilter
		selectedArgs = make([]any, 0, len(config.CardIDs))
		for _, id := range config.CardIDs {
			selected[id] = true
			selectedArgs = append(selectedArgs, id)
		}
	}
	cards, err := loadPracticeRecords[Card](tx, cardQuery, append([]any{owner, "cards"}, selectedArgs...)...)
	if err != nil {
		return "", nil, nil, err
	}
	byID := map[string]Card{}
	for _, card := range cards {
		if card.Deleted || (config.Selection == "manual" && !selected[card.ID]) {
			continue
		}
		if len(selectedCollections) > 0 {
			if selectedCollections[card.CollectionID] {
				byID[card.ID] = card
			}
		} else if config.CollectionID == "all" || (config.CollectionID == "unassigned" && active[card.CollectionID] == "") || card.CollectionID == config.CollectionID {
			byID[card.ID] = card
		}
	}
	if config.Selection == "manual" && len(byID) != len(selected) {
		return "", nil, nil, practiceIssue{400, "部分卡片已删除或移出当前卡片库，请重新选择"}
	}
	var progress map[practicePair]ReviewCardState
	if config.Scope != "all" {
		var learner string
		if len(learnerIDs) > 0 {
			learner = learnerIDs[0]
		}
		var cardFilter []string
		if config.Selection == "manual" {
			cardFilter = config.CardIDs
		}
		attempts, err := loadLearnerAttempts(tx, owner, learner, cardFilter)
		if err != nil {
			return "", nil, nil, err
		}
		loc, err := familyReviewLocation(tx, owner)
		if err != nil {
			return "", nil, nil, err
		}
		progress = schedulerFromEnv().Evaluate(attempts, loc, time.Now())
	}
	candidates := map[string][]string{}
	for _, mode := range practiceModes {
		if config.Counts[mode] == 0 {
			continue
		}
		for id, card := range byID {
			if !eligiblePracticeCard(card, mode) {
				continue
			}
			record := progress[practicePair{id, mode}]
			if config.Scope == "due" && record.AttemptsCount > 0 && !record.IsDueToday ||
				config.Scope == "mistakes" && (record.LastResult == "" || record.LastResult == "correct") {
				continue
			}
			candidates[mode] = append(candidates[mode], id)
		}
	}
	return name, byID, candidates, nil
}

// Match each slot to a distinct card. Reassigning earlier picks keeps flexible
// modes from taking cards needed by a more constrained mode.
func allocatePractice(counts map[string]int, candidates map[string][]string) ([]practicePick, error) {
	var slots []string
	for _, mode := range practiceModes {
		for range counts[mode] {
			slots = append(slots, mode)
		}
		list := candidates[mode]
		rand.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	}
	assigned := make([]string, len(slots))
	owner := map[string]int{}
	var assign func(int, map[string]bool) bool
	assign = func(slot int, seen map[string]bool) bool {
		for _, id := range candidates[slots[slot]] {
			if seen[id] {
				continue
			}
			seen[id] = true
			if previous, used := owner[id]; !used || assign(previous, seen) {
				owner[id], assigned[slot] = slot, id
				return true
			}
		}
		return false
	}
	missing := map[string]int{}
	for i, mode := range slots {
		if !assign(i, map[string]bool{}) {
			missing[mode]++
		}
	}
	if len(missing) != 0 {
		var messages []string
		for _, mode := range practiceModes {
			if missing[mode] > 0 {
				messages = append(messages, fmt.Sprintf("%s少 %d 题", practiceModeLabels[mode], missing[mode]))
			}
		}
		return nil, practiceIssue{422, "可选卡片不足：" + strings.Join(messages, "，") + "。请调整题数、范围或勾选的卡片。"}
	}
	picks := make([]practicePick, len(slots))
	for i, mode := range slots {
		picks[i] = practicePick{assigned[i], mode}
	}
	rand.Shuffle(len(picks), func(i, j int) { picks[i], picks[j] = picks[j], picks[i] })
	return picks, nil
}

func composePractice(tx *sql.Tx, owner string, config practiceConfig, picks []practicePick, learnerIDs ...string) (practicePaper, []practicePick, error) {
	var paper practicePaper
	if err := validatePracticeConfig(&config); err != nil {
		return paper, nil, err
	}
	groupName, byID, eligible, err := practiceCandidates(tx, owner, config, learnerIDs...)
	if err != nil {
		return paper, nil, err
	}
	if picks == nil {
		picks, err = allocatePractice(config.Counts, eligible)
		if err != nil {
			return paper, nil, err
		}
	}
	remaining := map[string]int{}
	allowed := map[practicePair]bool{}
	for mode, count := range config.Counts {
		remaining[mode] = count
		for _, id := range eligible[mode] {
			allowed[practicePair{id, mode}] = true
		}
	}
	paper = practicePaper{Config: config, CollectionName: groupName, GradingRuleVersion: currentGradingRuleVersion}
	seen := map[string]bool{}
	for _, pick := range picks {
		if seen[pick.CardID] || remaining[pick.Mode] <= 0 || !allowed[practicePair{pick.CardID, pick.Mode}] {
			return practicePaper{}, nil, practiceIssue{409, "题目或卡片状态已变化，请重新组卷预览"}
		}
		seen[pick.CardID] = true
		remaining[pick.Mode]--
		paper.Questions = append(paper.Questions, practicePaperQuestion{Card: byID[pick.CardID], Mode: pick.Mode})
	}
	for _, count := range remaining {
		if count != 0 {
			return practicePaper{}, nil, practiceIssue{409, "题数已变化，请重新组卷预览"}
		}
	}
	data, err := json.Marshal(paper)
	if err != nil {
		return practicePaper{}, nil, err
	}
	hash := sha256.Sum256(data)
	paper.PreviewHash = hex.EncodeToString(hash[:])
	return paper, picks, nil
}

func buildPracticeTokens(question practicePaperQuestion) []string {
	var tokens []string
	switch question.Mode {
	case "word-order":
		for _, letter := range question.Card.Word {
			tokens = append(tokens, string(letter))
		}
	case "order":
		tokens = strings.Fields(question.Card.Word)
	default:
		return nil
	}
	original := strings.Join(tokens, "\x00")
	rand.Shuffle(len(tokens), func(i, j int) { tokens[i], tokens[j] = tokens[j], tokens[i] })
	if strings.Join(tokens, "\x00") == original {
		for i := 1; i < len(tokens); i++ {
			if tokens[i] != tokens[0] {
				tokens[0], tokens[i] = tokens[i], tokens[0]
				break
			}
		}
	}
	return tokens
}

func (s *store) previewPractice(w http.ResponseWriter, r *http.Request) {
	var config practiceConfig
	if readJSON(w, r, &config) != nil {
		writePracticeError(w, practiceIssue{400, "组卷配置无效"})
		return
	}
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
	paper, picks, err := composePractice(tx, owner, config, nil, learnerID)
	if err != nil {
		writePracticeError(w, err)
		return
	}
	type previewQuestion struct {
		practicePick
		Text string `json:"text"`
	}
	questions := make([]previewQuestion, len(picks))
	for i, pick := range picks {
		questions[i] = previewQuestion{pick, paper.Questions[i].Card.Word}
	}
	writeJSON(w, 200, map[string]any{"previewHash": paper.PreviewHash, "questions": questions})
}
