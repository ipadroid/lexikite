package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

const backupLimit = 64 << 20

func readBackup(w http.ResponseWriter, r *http.Request, value any) bool {
	err := readLimitedJSON(w, r, value, backupLimit)
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return true
	case errors.As(err, &tooLarge):
		http.Error(w, "备份超过 64 MiB，请使用本机数据目录备份恢复", http.StatusRequestEntityTooLarge)
	default:
		http.Error(w, "无效备份", 400)
	}
	return false
}

func restoreAttemptResult(card Card, attempt *Attempt) error {
	switch attempt.Result {
	case "correct", "assisted", "incorrect", "revealed", "different":
		// 已有结果的历史作答保留原判分与版本，不重判；仅接受已知版本 1/2。
		if attempt.RuleVersion == gradingRuleVersionV1 || attempt.RuleVersion == gradingRuleVersionV2 {
			return nil
		}
	case "":
		// 无结果的 v0 仅按 V1 兼容填充；显式 V2 则按 V2 填充；未知版本拒绝。
		version := attempt.RuleVersion
		if version == 0 {
			version = gradingRuleVersionV1
		}
		if (version == gradingRuleVersionV1 || version == gradingRuleVersionV2) && validateAttemptCard(card, *attempt) == nil {
			result, err := gradeVersion(card, *attempt, version)
			if err != nil {
				return err
			}
			attempt.Result = result
			attempt.RuleVersion = version
			return nil
		}
	}
	return errors.New("备份答题结果或版本无效")
}

func (s *store) deleteCollectionTx(tx *sql.Tx, c Collection) (int64, error) {
	body, _ := json.Marshal(c)
	if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,'collections',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", s.owner, c.ID, string(body)); err != nil {
		return 0, err
	}
	// R13 v2：软删卡片库在同一事务内产生 delete 变更；卡片解绑由 detach 助手逐条发事件。
	if _, _, err := recordSyncChangeTx(context.Background(), tx, s.owner, "collections", c.ID, body, ""); err != nil {
		return 0, err
	}
	return detachCardsFromCollectionTx(context.Background(), tx, s.owner, c.ID)
}
func (s *store) restoreUser(w http.ResponseWriter, r *http.Request) {
	// fail-closed：无账号作用域不得恢复（旧全局表路径已删除），学生模式不得恢复。
	if s.owner == "" {
		http.Error(w, "需要登录后恢复备份", http.StatusForbidden)
		return
	}
	if u := currentUser(r); u != nil {
		if u.ID != s.owner {
			http.Error(w, "需要登录后恢复备份", http.StatusForbidden)
			return
		}
		if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
			http.Error(w, "当前为学习模式，仅家长模式可恢复备份", http.StatusForbidden)
			return
		}
	}
	// legacyLearnerId/contentOnly 与既有恢复接口一致，作为备份 JSON 同级字段随请求体提交：
	// legacyLearnerId 仅用于旧备份中 learnerId 为空的作答归属确认；contentOnly=true 时完全跳过 attempts。
	var b struct {
		Version         int             `json:"version"`
		Courses         []Course        `json:"courses"`
		CourseSections  []CourseSection `json:"courseSections"`
		Cards           []Card          `json:"cards"`
		Collections     []Collection    `json:"collections"`
		Attempts        []Attempt       `json:"attempts"`
		LegacyLearnerID string          `json:"legacyLearnerId,omitempty"`
		ContentOnly     bool            `json:"contentOnly,omitempty"`
	}
	if !readBackup(w, r, &b) {
		return
	}
	if b.Version != 1 {
		http.Error(w, "无效备份", 400)
		return
	}
	for i := range b.Courses {
		if validateCourse(&b.Courses[i]) != nil {
			http.Error(w, "教材无效", 400)
			return
		}
		b.Courses[i].Restore = false
	}
	for i := range b.CourseSections {
		if validateCourseSection(&b.CourseSections[i]) != nil {
			http.Error(w, "册次无效", 400)
			return
		}
		b.CourseSections[i].Restore = false
	}
	for i := range b.Collections {
		if validateCollection(&b.Collections[i]) != nil {
			http.Error(w, "卡片库无效", 400)
			return
		}
		cleanEmptyCollectionLabels(&b.Collections[i])
		b.Collections[i].Restore = false
	}
	for i := range b.Cards {
		if validateCard(&b.Cards[i]) != nil {
			http.Error(w, "卡片无效", 400)
			return
		}
		b.Cards[i].Restore = false
	}
	if !b.ContentOnly {
		for _, a := range b.Attempts {
			if validateAttempt(a) != nil {
				http.Error(w, "答题记录无效", 400)
				return
			}
		}
	}
	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	tx, err := s.Begin()
	if err != nil {
		http.Error(w, "导入失败", 500)
		return
	}
	defer tx.Rollback()
	insert := func(kind, id string, value any) (int64, error) {
		body, _ := json.Marshal(value)
		res, err := tx.Exec("INSERT OR IGNORE INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)", s.owner, kind, id, string(body))
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		// R13 v2：恢复真正新增的行同事务发变更；INSERT OR IGNORE 命中的既有行不重复发。
		if n == 1 {
			if _, _, err := recordSyncChangeTx(context.Background(), tx, s.owner, kind, id, body, ""); err != nil {
				return 0, err
			}
		}
		return n, nil
	}
	var addedCourses, addedSections, addedCollections, addedCards, addedAttempts int64
	if !b.ContentOnly {
		legacyLearnerID := strings.TrimSpace(b.LegacyLearnerID)
		knownLearners := map[string]bool{}
		archivedLearners := map[string]bool{}
		rows, err := tx.QueryContext(r.Context(), `SELECT id,archived FROM learners WHERE user_id=?`, s.owner)
		if err != nil {
			http.Error(w, "无法读取学习档案", 500)
			return
		}
		for rows.Next() {
			var lid string
			var archived int
			if err := rows.Scan(&lid, &archived); err != nil {
				rows.Close()
				http.Error(w, "无法读取学习档案", 500)
				return
			}
			knownLearners[lid] = true
			if archived != 0 {
				archivedLearners[lid] = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			http.Error(w, "无法读取学习档案", 500)
			return
		}
		if legacyLearnerID != "" && (!knownLearners[legacyLearnerID] || archivedLearners[legacyLearnerID]) {
			http.Error(w, "指定的旧备份恢复目标不属于当前家庭或已归档；未恢复任何数据", http.StatusConflict)
			return
		}
		for i := range b.Attempts {
			if b.Attempts[i].LearnerID == "" {
				if legacyLearnerID == "" {
					http.Error(w, "备份含未映射的学习档案；未恢复任何数据，请使用家庭备份或选择恢复目标", http.StatusConflict)
					return
				}
				b.Attempts[i].LearnerID = legacyLearnerID
			} else if !knownLearners[b.Attempts[i].LearnerID] {
				http.Error(w, "备份含未映射的学习档案；未恢复任何数据，请使用家庭备份或选择恢复目标", http.StatusConflict)
				return
			}
		}
	}
	for _, course := range b.Courses {
		n, err := insert("courses", course.ID, course)
		if err != nil {
			http.Error(w, "导入失败", 500)
			return
		}
		addedCourses += n
	}
	for _, section := range b.CourseSections {
		if !section.Deleted {
			var course Course
			if readRecord(tx, s.owner, "courses", section.CourseID, &course) != nil || course.Deleted {
				http.Error(w, "备份教材缺失", 400)
				return
			}
		}
		n, err := insert("course_sections", section.ID, section)
		if err != nil {
			http.Error(w, "导入失败", 500)
			return
		}
		addedSections += n
	}
	for _, c := range b.Collections {
		if c.CourseSectionID != "" {
			var section CourseSection
			if readRecord(tx, s.owner, "course_sections", c.CourseSectionID, &section) != nil || section.Deleted {
				c.CourseSectionID = ""
				c.UnitCode = ""
				c.SortOrder = 0
			}
		}
		n, err := insert("collections", c.ID, c)
		if err != nil {
			http.Error(w, "导入失败", 500)
			return
		}
		addedCollections += n
	}
	for _, c := range b.Cards {
		if c.CollectionID != "" {
			var group Collection
			if readRecord(tx, s.owner, "collections", c.CollectionID, &group) != nil || group.Deleted {
				c.CollectionID = ""
			}
		}
		n, err := insert("cards", c.ID, c)
		if err != nil {
			http.Error(w, "导入失败", 500)
			return
		}
		addedCards += n
	}
	if !b.ContentOnly {
		for _, a := range b.Attempts {
			var c Card
			if readRecord(tx, s.owner, "cards", a.CardID, &c) != nil {
				http.Error(w, "备份卡片缺失", 400)
				return
			}
			if err := restoreAttemptResult(c, &a); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			// R13 双写走统一入口：同内容重复导入幂等保留（不计新增），同 ID 异内容整批冲突回滚并返回 409（不再无声忽略）。
			_, inserted, err := insertAttemptTx(r.Context(), tx, s.owner, a)
			if errors.Is(err, errAttemptConflict) {
				http.Error(w, "备份含与已有记录冲突的答题记录；未恢复任何数据", http.StatusConflict)
				return
			}
			if err != nil {
				http.Error(w, "导入失败", 500)
				return
			}
			if inserted {
				addedAttempts++
			}
		}
	}
	totalAdded := addedCourses + addedSections + addedCollections + addedCards + addedAttempts
	if totalAdded > 0 {
		if actor, ok := auditActorFromRequest(r); ok {
			changed := make([]string, 0, 5)
			if addedCourses > 0 {
				changed = append(changed, "courses")
			}
			if addedSections > 0 {
				changed = append(changed, "courseSections")
			}
			if addedCollections > 0 {
				changed = append(changed, "collections")
			}
			if addedCards > 0 {
				changed = append(changed, "cards")
			}
			if addedAttempts > 0 {
				changed = append(changed, "attempts")
			}
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor,
				Area:          auditAreaForOwner(s.owner, actor),
				Module:        "backups",
				Action:        "backup_restore",
				TargetType:    "backup",
				TargetID:      s.owner,
				TargetLabel:   "账号备份恢复",
				Summary:       fmt.Sprintf("备份恢复合并完成（新增卡片库 %d、卡片 %d、教材 %d、册次 %d、记录 %d）", addedCollections, addedCards, addedCourses, addedSections, addedAttempts),
				ChangedFields: changed,
				Details: map[string]any{
					"addedCourses":     addedCourses,
					"addedSections":    addedSections,
					"addedCollections": addedCollections,
					"addedCards":       addedCards,
					"addedAttempts":    addedAttempts,
				},
			}); err != nil {
				http.Error(w, "导入失败", 500)
				return
			}
		}
	}
	if tx.Commit() != nil {
		http.Error(w, "导入失败", 500)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "已合并到当前账号；已有ID保留"})
}

func (a *authService) libraryRoutes(mux *http.ServeMux) {
	public := a.store.scope("@public")
	mux.HandleFunc("GET /api/public/collections", func(w http.ResponseWriter, r *http.Request) {
		records, err := public.list("collections")
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		cards, _ := public.list("cards")
		counts := map[string]int{}
		for _, raw := range cards {
			var c Card
			_ = json.Unmarshal(raw, &c)
			if !c.Deleted {
				counts[c.CollectionID]++
			}
		}
		result := []map[string]any{}
		for _, raw := range records {
			var c Collection
			_ = json.Unmarshal(raw, &c)
			if c.Published && !c.Archived && !c.Deleted {
				result = append(result, map[string]any{"id": c.ID, "name": c.Name, "description": c.Description, "cardCount": counts[c.ID]})
			}
		}
		writeJSON(w, 200, result)
	})
	mux.HandleFunc("GET /api/public/collections/{id}", func(w http.ResponseWriter, r *http.Request) {
		var c Collection
		if public.get("collections", r.PathValue("id"), &c) != nil || !c.Published || c.Archived || c.Deleted {
			http.Error(w, "卡片库不可用", 404)
			return
		}
		if c.CourseSectionID != "" {
			var section CourseSection
			var course Course
			if public.getUserRecord("course_sections", c.CourseSectionID, &section) != nil || !section.availableInPublicCatalog() ||
				public.getUserRecord("courses", section.CourseID, &course) != nil || course.Deleted || course.Archived {
				c.CourseSectionID, c.UnitCode, c.SortOrder = "", "", 0
			}
		}
		raw, _ := public.list("cards")
		cards := []Card{}
		for _, entry := range raw {
			var card Card
			_ = json.Unmarshal(entry, &card)
			if card.CollectionID == c.ID && !card.Deleted {
				cards = append(cards, card)
			}
		}
		c.Labels = nil
		writeJSON(w, 200, map[string]any{"collection": c, "cards": cards})
	})
	mux.HandleFunc("POST /api/public/collections/{id}/copy", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		var input struct {
			RequestID string `json:"requestId"`
		}
		if readJSON(w, r, &input) != nil || len(input.RequestID) < 8 || len(input.RequestID) > 100 {
			http.Error(w, "复制请求无效", 400)
			return
		}
		a.store.writerMutex().Lock()
		defer a.store.writerMutex().Unlock()
		tx, err := a.store.Begin()
		if err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		defer tx.Rollback()
		if replayCopyReceipt(w, tx, u.ID, input.RequestID, "collection", r.PathValue("id")) {
			return
		}
		var source Collection
		if readRecord(tx, "@public", "collections", r.PathValue("id"), &source) != nil || !source.Published || source.Deleted || source.Archived {
			http.Error(w, "公共卡片库不可用", 404)
			return
		}
		copy := source
		copy.ID = randomID()
		copy.Name = string([]rune(copy.Name)[:min(60, len([]rune(copy.Name)))]) + "（我的副本）"
		copy.SourceID = source.ID
		copy.Published = false
		copy.Restore = false
		copy.Labels = nil
		copy.CourseSectionID, copy.UnitCode, copy.SortOrder = "", "", 0
		body, _ := json.Marshal(copy)
		if _, err = tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,'collections',?,?)", u.ID, copy.ID, string(body)); err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		if _, _, err = recordSyncChangeTx(context.Background(), tx, u.ID, "collections", copy.ID, body, ""); err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		rows, err := tx.Query("SELECT body FROM user_records WHERE owner='@public' AND kind='cards' AND json_extract(body,'$.collectionId')=?", source.ID)
		if err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		cards := []Card{}
		for rows.Next() {
			var raw string
			_ = rows.Scan(&raw)
			var c Card
			if json.Unmarshal([]byte(raw), &c) != nil || c.Deleted {
				continue
			}
			c.ID = randomID()
			c.CollectionID = copy.ID
			c.Restore = false
			cards = append(cards, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		for _, c := range cards {
			body, _ := json.Marshal(c)
			if _, err = tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,'cards',?,?)", u.ID, c.ID, string(body)); err != nil {
				http.Error(w, "复制失败", 500)
				return
			}
			if _, _, err = recordSyncChangeTx(context.Background(), tx, u.ID, "cards", c.ID, body, ""); err != nil {
				http.Error(w, "复制失败", 500)
				return
			}
		}
		result := map[string]any{"collection": copy, "cards": cards}
		body, _ = json.Marshal(result)
		if _, err = tx.Exec("INSERT INTO copy_requests(owner,request_id,body) VALUES(?,?,?)", u.ID, input.RequestID, string(body)); err != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		if actor, ok := auditActorFromRequest(r); ok {
			sourceLabel := truncateAuditText(source.Name, 80)
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor,
				Area:          "personal",
				Module:        "collections",
				Action:        "copy",
				TargetType:    "collection",
				TargetID:      copy.ID,
				TargetLabel:   sourceLabel,
				Summary:       fmt.Sprintf("复制公共卡片库「%s」（含 %d 张卡片）", sourceLabel, len(cards)),
				ChangedFields: []string{"sourceId", "cards"},
				Details: map[string]any{
					"sourceCollectionId": source.ID,
					"sourceName":         sourceLabel,
					"copiedCards":        len(cards),
				},
			}); err != nil {
				http.Error(w, "复制失败", 500)
				return
			}
		}
		if tx.Commit() != nil {
			http.Error(w, "复制失败", 500)
			return
		}
		writeJSON(w, 201, result)
	})
	mux.HandleFunc("GET /api/auth/legacy", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "旧版数据迁移入口已停用", 403)
	})
	mux.HandleFunc("POST /api/auth/import-legacy", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "旧版数据迁移入口已停用", 403)
	})
	a.publicCatalogRoutes(mux)
}

func (a *authService) adminLibraryRoutes(mux *http.ServeMux) {
	public := a.store.scope("@public")
	mux.HandleFunc("POST /api/admin/public/collections/labels", public.addPublicCollectionLabels)
	publicMux := http.NewServeMux()
	public.routes(publicMux)
	public.collectionRoutes(publicMux)
	mux.Handle("/api/admin/public/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if currentAdmin(r) == nil {
			http.Error(w, "需要平台管理员权限", 403)
			return
		}
		tail := strings.TrimPrefix(r.URL.Path, "/api/admin/public/")
		if !isAllowedPublicAdminTail(tail) {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet && tail == "collections" && r.URL.Query().Get("withCount") == "1" {
			handleAdminPublicCollectionsWithCount(w, public)
			return
		}
		if r.Method == http.MethodGet && tail == "cards" && (r.URL.Query().Has("page") || r.URL.Query().Has("pageSize")) {
			handleAdminPublicCardsPage(w, r, public)
			return
		}
		clone := r.Clone(r.Context())
		url := *r.URL
		url.Path = "/api/" + tail
		clone.URL = &url
		publicMux.ServeHTTP(w, clone)
	}))
}

type adminPublicCollectionItem struct {
	Collection
	CardCount int `json:"cardCount"`
}

type adminPublicCardsPageResponse struct {
	Items         []Card `json:"items"`
	Deleted       []Card `json:"deleted"`
	Total         int    `json:"total"`
	Page          int    `json:"page"`
	PageSize      int    `json:"pageSize"`
	TotalPages    int    `json:"totalPages"`
	HasCustomSort bool   `json:"hasCustomSort"`
}

func handleAdminPublicCollectionsWithCount(w http.ResponseWriter, public *store) {
	rawCols, err := public.list("collections")
	if err != nil {
		http.Error(w, "读取公共卡片库失败", 500)
		return
	}
	rawCards, err := public.list("cards")
	if err != nil {
		http.Error(w, "读取公共卡片失败", 500)
		return
	}
	counts := map[string]int{}
	for _, raw := range rawCards {
		var card Card
		if json.Unmarshal(raw, &card) == nil && !card.Deleted {
			counts[card.CollectionID]++
		}
	}
	items := make([]adminPublicCollectionItem, 0, len(rawCols))
	for _, raw := range rawCols {
		var col Collection
		if json.Unmarshal(raw, &col) != nil {
			continue
		}
		items = append(items, adminPublicCollectionItem{
			Collection: col,
			CardCount:  counts[col.ID],
		})
	}
	writeJSON(w, 200, items)
}

func sortAdminCards(cards []Card) {
	sort.Slice(cards, func(i, j int) bool {
		a, b := cards[i], cards[j]
		if a.SortOrder > 0 && b.SortOrder > 0 && a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		if a.SortOrder > 0 && b.SortOrder <= 0 {
			return true
		}
		if b.SortOrder > 0 && a.SortOrder <= 0 {
			return false
		}
		aw, bw := strings.ToLower(a.Word), strings.ToLower(b.Word)
		if aw != bw {
			return aw < bw
		}
		if a.Word != b.Word {
			return a.Word < b.Word
		}
		return a.ID < b.ID
	})
}

func handleAdminPublicCardsPage(w http.ResponseWriter, r *http.Request, public *store) {
	q := r.URL.Query()
	page := 1
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("page"))); err == nil && v > 0 {
		page = v
	}
	pageSize := 10
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("pageSize"))); err == nil && v > 0 {
		pageSize = v
	}
	if pageSize > 100 {
		pageSize = 100
	}
	collectionID := strings.TrimSpace(q.Get("collectionId"))
	if collectionID == "" {
		collectionID = "all"
	}

	rawCols, err := public.list("collections")
	if err != nil {
		http.Error(w, "读取公共卡片库失败", 500)
		return
	}
	activeGroups := map[string]bool{}
	for _, raw := range rawCols {
		var col Collection
		if json.Unmarshal(raw, &col) == nil && !col.Deleted && !col.Archived {
			activeGroups[col.ID] = true
		}
	}

	rawCards, err := public.list("cards")
	if err != nil {
		http.Error(w, "读取公共卡片失败", 500)
		return
	}

	matchesScope := func(c Card) bool {
		switch collectionID {
		case "all":
			return true
		case "unassigned":
			return c.CollectionID == "" || !activeGroups[c.CollectionID]
		default:
			return c.CollectionID == collectionID
		}
	}

	matched := make([]Card, 0)
	deleted := make([]Card, 0)
	hasCustomSort := false
	for _, raw := range rawCards {
		var c Card
		if json.Unmarshal(raw, &c) != nil {
			continue
		}
		if !matchesScope(c) {
			continue
		}
		if c.Deleted {
			deleted = append(deleted, c)
			continue
		}
		if c.SortOrder > 0 {
			hasCustomSort = true
		}
		matched = append(matched, c)
	}

	sortAdminCards(matched)
	sortAdminCards(deleted)

	total := len(matched)
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
		if page > totalPages {
			page = totalPages
		}
	} else {
		page = 1
	}

	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	writeJSON(w, 200, adminPublicCardsPageResponse{
		Items:         matched[start:end],
		Deleted:       deleted,
		Total:         total,
		Page:          page,
		PageSize:      pageSize,
		TotalPages:    totalPages,
		HasCustomSort: hasCustomSort,
	})
}
