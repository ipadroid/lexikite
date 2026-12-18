package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// publicCatalogCollectionItem 表示公共教材目录中对外展示的已发布单元卡片库。
type publicCatalogCollectionItem struct {
	Collection
	CardCount int `json:"cardCount"`
}

// publicCatalogSectionNode 表示公共教材目录中的册次节点。
type publicCatalogSectionNode struct {
	CourseSection
	Collections    []publicCatalogCollectionItem `json:"collections"`
	UnitCount      int                           `json:"unitCount"`
	CardCount      int                           `json:"cardCount"`
	Added          bool                          `json:"added"`
	LocalSectionID string                        `json:"localSectionId,omitempty"`
	NewUnitCount   int                           `json:"newUnitCount,omitempty"`
}

// publicCatalogCourseNode 表示公共教材目录中的教材节点。
type publicCatalogCourseNode struct {
	Course
	Sections []publicCatalogSectionNode `json:"sections"`
}

// publicCatalogResponse 表示公共教材目录接口响应。
type publicCatalogResponse struct {
	Courses []publicCatalogCourseNode `json:"courses"`
}

// publicSectionCollectionMapping 表示公共单元卡片库与家庭本地卡片库的映射关系。
type publicSectionCollectionMapping struct {
	SourceID     string `json:"sourceId"`
	CollectionID string `json:"collectionId"`
	Name         string `json:"name"`
	UnitCode     string `json:"unitCode,omitempty"`
	SortOrder    int    `json:"sortOrder,omitempty"`
}

// addPublicSectionResponse 表示按册一键添加到家庭空间的响应。
type addPublicSectionResponse struct {
	AlreadyAdded bool                             `json:"alreadyAdded"`
	Course       Course                           `json:"course"`
	Section      CourseSection                    `json:"section"`
	Collections  []Collection                     `json:"collections"`
	Mappings     []publicSectionCollectionMapping `json:"mappings"`
	CopiedUnits  int                              `json:"copiedUnits"`
	CopiedCards  int                              `json:"copiedCards"`
}

func (a *authService) publicCatalogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/public/catalog", a.handlePublicCatalog)
	mux.HandleFunc("POST /api/public/sections/{id}/add", a.handleAddPublicSection)
}

func (a *authService) handlePublicCatalog(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	public := a.store.scope("@public")

	courses, err := public.listCoursesContext(r.Context())
	if err != nil {
		http.Error(w, "读取公共教材目录失败", 500)
		return
	}
	sections, err := public.listCourseSectionsContext(r.Context(), "")
	if err != nil {
		http.Error(w, "读取公共册次失败", 500)
		return
	}
	rawCollections, err := public.listRead(r.Context(), "collections")
	if err != nil {
		http.Error(w, "读取公共卡片库失败", 500)
		return
	}
	rawCards, err := public.listRead(r.Context(), "cards")
	if err != nil {
		http.Error(w, "读取公共卡片失败", 500)
		return
	}

	// 统计每个公共卡片库下未删除的卡片数量。
	cardCounts := map[string]int{}
	for _, raw := range rawCards {
		var card Card
		if json.Unmarshal(raw, &card) == nil && !card.Deleted {
			cardCounts[card.CollectionID]++
		}
	}

	// 收集当前家庭已添加的公共册次映射（sourceId -> localSectionId）及各本地册次已有单元 sourceId。
	addedSectionBySource := map[string]string{}
	localUnitSourcesBySection := map[string]map[string]bool{}
	if u != nil && u.ID != "" {
		userSections, listErr := a.store.scope(u.ID).listCourseSectionsContext(r.Context(), "")
		if listErr == nil {
			for _, s := range userSections {
				if !s.Deleted && s.SourceID != "" {
					if _, exists := addedSectionBySource[s.SourceID]; !exists {
						addedSectionBySource[s.SourceID] = s.ID
					}
				}
			}
		}
		if len(addedSectionBySource) > 0 {
			if userCols, colErr := a.store.scope(u.ID).listRead(r.Context(), "collections"); colErr == nil {
				for _, raw := range userCols {
					var c Collection
					if json.Unmarshal(raw, &c) == nil && !c.Deleted && c.CourseSectionID != "" && c.SourceID != "" {
						if localUnitSourcesBySection[c.CourseSectionID] == nil {
							localUnitSourcesBySection[c.CourseSectionID] = map[string]bool{}
						}
						localUnitSourcesBySection[c.CourseSectionID][c.SourceID] = true
					}
				}
			}
		}
	}

	// 仅保留 published=true、未删除、未归档且归属于某个册次的公共单元卡片库。
	collectionsBySection := map[string][]Collection{}
	for _, raw := range rawCollections {
		var c Collection
		if json.Unmarshal(raw, &c) != nil {
			continue
		}
		if !c.Published || c.Deleted || c.Archived || c.CourseSectionID == "" {
			continue
		}
		c.Labels = nil
		collectionsBySection[c.CourseSectionID] = append(collectionsBySection[c.CourseSectionID], c)
	}

	sectionsByCourse := map[string][]publicCatalogSectionNode{}
	for _, s := range sections {
		if !s.availableInPublicCatalog() {
			continue
		}
		units := collectionsBySection[s.ID]
		if len(units) == 0 {
			continue
		}
		sortCollectionsInCatalog(units)
		items := make([]publicCatalogCollectionItem, 0, len(units))
		totalCards := 0
		for _, unit := range units {
			count := cardCounts[unit.ID]
			totalCards += count
			items = append(items, publicCatalogCollectionItem{
				Collection: unit,
				CardCount:  count,
			})
		}
		localID := addedSectionBySource[s.ID]
		newUnitCount := 0
		if localID != "" {
			existingSources := localUnitSourcesBySection[localID]
			for _, unit := range units {
				if !existingSources[unit.ID] {
					newUnitCount++
				}
			}
		}
		sectionsByCourse[s.CourseID] = append(sectionsByCourse[s.CourseID], publicCatalogSectionNode{
			CourseSection:  s,
			Collections:    items,
			UnitCount:      len(items),
			CardCount:      totalCards,
			Added:          localID != "",
			LocalSectionID: localID,
			NewUnitCount:   newUnitCount,
		})
	}

	courseNodes := make([]publicCatalogCourseNode, 0, len(courses))
	for _, c := range courses {
		if c.Deleted || c.Archived {
			continue
		}
		courseSections := sectionsByCourse[c.ID]
		if len(courseSections) == 0 {
			continue
		}
		courseNodes = append(courseNodes, publicCatalogCourseNode{
			Course:   c,
			Sections: courseSections,
		})
	}

	writeJSON(w, 200, publicCatalogResponse{Courses: courseNodes})
}

func (a *authService) handleAddPublicSection(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	sectionID := strings.TrimSpace(r.PathValue("id"))
	if sectionID == "" {
		http.Error(w, "册次 ID 无效", 400)
		return
	}

	var input struct {
		RequestID string `json:"requestId"`
	}
	if r.Body != nil {
		err := readJSON(w, r, &input)
		if err != nil && err != io.EOF {
			http.Error(w, "添加请求无效", 400)
			return
		}
	}
	input.RequestID = strings.TrimSpace(input.RequestID)
	if input.RequestID != "" && (len(input.RequestID) < 8 || len(input.RequestID) > 100) {
		http.Error(w, "requestId 长度需在 8 到 100 之间", 400)
		return
	}

	a.store.writerMutex().Lock()
	defer a.store.writerMutex().Unlock()

	tx, err := a.store.Begin()
	if err != nil {
		http.Error(w, "添加失败", 500)
		return
	}
	defer tx.Rollback()

	if replayCopyReceipt(w, tx, u.ID, input.RequestID, "section", sectionID) {
		return
	}

	// 读取并校验公共册次与所属公共教材。
	var pubSection CourseSection
	if readRecord(tx, "@public", "course_sections", sectionID, &pubSection) != nil || !pubSection.availableInPublicCatalog() {
		http.Error(w, "公共册次不可用", 404)
		return
	}
	var pubCourse Course
	if readRecord(tx, "@public", "courses", pubSection.CourseID, &pubCourse) != nil || pubCourse.Deleted || pubCourse.Archived {
		http.Error(w, "公共教材不可用", 404)
		return
	}

	// 读取该公共册次下所有已发布、未删除、未归档的单元卡片库。
	pubUnits, err := listPublicPublishedSectionCollectionsTx(tx, pubSection.ID)
	if err != nil {
		http.Error(w, "读取公共单元失败", 500)
		return
	}
	if len(pubUnits) == 0 {
		http.Error(w, "公共册次暂无已发布单元", 404)
		return
	}
	sortCollectionsInCatalog(pubUnits)

	// 检查当前家庭是否已添加过该公共册次（通过 sourceId 识别）。
	existingSection, found, err := findLocalSectionBySourceTx(tx, u.ID, pubSection.ID)
	if err != nil {
		http.Error(w, "检查已有册次失败", 500)
		return
	}
	if found {
		var existingCourse Course
		if err := readRecord(tx, u.ID, "courses", existingSection.CourseID, &existingCourse); err != nil {
			http.Error(w, "读取本地教材失败", 500)
			return
		}
		existingUnits, err := listLocalSectionCollectionsTx(tx, u.ID, existingSection.ID)
		if err != nil {
			http.Error(w, "读取本地单元失败", 500)
			return
		}
		existingSourceIDs := map[string]bool{}
		for _, unit := range existingUnits {
			if !unit.Deleted && unit.SourceID != "" {
				existingSourceIDs[unit.SourceID] = true
			}
		}
		copiedUnits := 0
		copiedCards := 0
		addedColIDs := make([]string, 0)
		for _, pubUnit := range pubUnits {
			if existingSourceIDs[pubUnit.ID] {
				continue
			}
			localUnit, cardsCount, copyErr := copyPublicUnitToSectionTx(tx, u.ID, existingSection.ID, pubUnit)
			if copyErr != nil {
				http.Error(w, "同步公共单元失败", 500)
				return
			}
			existingUnits = append(existingUnits, localUnit)
			addedColIDs = append(addedColIDs, localUnit.ID)
			copiedUnits++
			copiedCards += cardsCount
		}
		sortCollectionsInCatalog(existingUnits)
		resp := buildAddPublicSectionResponse(true, existingCourse, existingSection, existingUnits, copiedUnits, copiedCards)
		if err := saveCopyRequestIfNeededTx(tx, u.ID, input.RequestID, resp); err != nil {
			http.Error(w, "保存请求记录失败", 500)
			return
		}
		if copiedUnits > 0 || copiedCards > 0 {
			if actor, ok := auditActorFromRequest(r); ok {
				sourceLabel := truncateAuditText(pubCourse.Name+" / "+pubSection.Name, 80)
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          "personal",
					Module:        "textbooks",
					Action:        "copy",
					TargetType:    "course_section",
					TargetID:      existingSection.ID,
					TargetLabel:   sourceLabel,
					Summary:       fmt.Sprintf("同步公共册次「%s」新增单元（新增 %d 个卡片库、%d 张卡片）", sourceLabel, copiedUnits, copiedCards),
					ChangedFields: []string{"collections", "cards"},
					Details: map[string]any{
						"alreadyAdded":    true,
						"sourceCourseId":  pubCourse.ID,
						"sourceSectionId": pubSection.ID,
						"localCourseId":   existingCourse.ID,
						"copiedUnits":     copiedUnits,
						"copiedCards":     copiedCards,
						"collectionIds":   limitedIDList(addedColIDs, 50),
					},
				}); err != nil {
					http.Error(w, "添加失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "添加失败", 500)
			return
		}
		writeJSON(w, 200, resp)
		return
	}

	// 查找当前家庭是否已有同一公共教材（按 sourceId 复用，避免同一套教材上下册重复建教材）。
	localCourse, courseFound, err := findLocalCourseBySourceTx(tx, u.ID, pubCourse.ID)
	if err != nil {
		http.Error(w, "检查本地教材失败", 500)
		return
	}
	if !courseFound {
		localCourse = pubCourse
		localCourse.ID = randomID()
		localCourse.SourceID = pubCourse.ID
		localCourse.Deleted = false
		localCourse.Restore = false
		localCourse.Archived = false
		if err := putOwnerRecordTx(tx, u.ID, "courses", localCourse.ID, localCourse); err != nil {
			http.Error(w, "复制教材失败", 500)
			return
		}
	}

	// 创建本地册次。
	localSection := pubSection
	localSection.ID = randomID()
	localSection.CourseID = localCourse.ID
	localSection.SourceID = pubSection.ID
	localSection.Deleted = false
	localSection.Restore = false
	localSection.Archived = false
	localSection.Published = nil
	if err := putOwnerRecordTx(tx, u.ID, "course_sections", localSection.ID, localSection); err != nil {
		http.Error(w, "复制册次失败", 500)
		return
	}

	// 批量复制该册下所有已发布单元卡片库及未删除卡片。
	copiedCollections := make([]Collection, 0, len(pubUnits))
	copiedCards := 0
	for _, pubUnit := range pubUnits {
		localUnit, cardsCount, copyErr := copyPublicUnitToSectionTx(tx, u.ID, localSection.ID, pubUnit)
		if copyErr != nil {
			http.Error(w, "复制单元或卡片失败", 500)
			return
		}
		copiedCards += cardsCount
		copiedCollections = append(copiedCollections, localUnit)
	}

	resp := buildAddPublicSectionResponse(false, localCourse, localSection, copiedCollections, len(copiedCollections), copiedCards)
	if err := saveCopyRequestIfNeededTx(tx, u.ID, input.RequestID, resp); err != nil {
		http.Error(w, "保存请求记录失败", 500)
		return
	}
	if actor, ok := auditActorFromRequest(r); ok {
		sourceLabel := truncateAuditText(pubCourse.Name+" / "+pubSection.Name, 80)
		colIDs := make([]string, 0, len(copiedCollections))
		for _, c := range copiedCollections {
			colIDs = append(colIDs, c.ID)
		}
		changed := []string{"courseSection", "collections", "cards"}
		if !courseFound {
			changed = append(changed, "course")
		}
		if err := insertAuditLogTx(tx, auditEntry{
			Actor:         actor,
			Area:          "personal",
			Module:        "textbooks",
			Action:        "copy",
			TargetType:    "course_section",
			TargetID:      localSection.ID,
			TargetLabel:   sourceLabel,
			Summary:       fmt.Sprintf("添加公共册次「%s」（复制 %d 个卡片库、%d 张卡片）", sourceLabel, len(copiedCollections), copiedCards),
			ChangedFields: changed,
			Details: map[string]any{
				"alreadyAdded":    false,
				"createdCourse":   !courseFound,
				"sourceCourseId":  pubCourse.ID,
				"sourceSectionId": pubSection.ID,
				"localCourseId":   localCourse.ID,
				"copiedUnits":     len(copiedCollections),
				"copiedCards":     copiedCards,
				"collectionIds":   limitedIDList(colIDs, 50),
			},
		}); err != nil {
			http.Error(w, "添加失败", 500)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "添加失败", 500)
		return
	}
	writeJSON(w, 200, resp)
}

func (s CourseSection) availableInPublicCatalog() bool {
	return !s.Deleted && !s.Archived && (s.Published == nil || *s.Published)
}

// copyPublicUnitToSectionTx 将一个公共单元卡片库及其未删除卡片复制到家庭本地册次下。
func copyPublicUnitToSectionTx(tx *sql.Tx, owner, localSectionID string, pubUnit Collection) (Collection, int, error) {
	localUnit := pubUnit
	localUnit.ID = randomID()
	localUnit.CourseSectionID = localSectionID
	localUnit.SourceID = pubUnit.ID
	localUnit.Published = false
	localUnit.Deleted = false
	localUnit.Restore = false
	localUnit.Archived = false
	localUnit.Labels = nil
	if err := putOwnerRecordTx(tx, owner, "collections", localUnit.ID, localUnit); err != nil {
		return Collection{}, 0, err
	}

	cards, err := listPublicCollectionCardsTx(tx, pubUnit.ID)
	if err != nil {
		return Collection{}, 0, err
	}
	copiedCards := 0
	for _, card := range cards {
		localCard := card
		localCard.ID = randomID()
		localCard.CollectionID = localUnit.ID
		localCard.Deleted = false
		localCard.Restore = false
		if err := putOwnerRecordTx(tx, owner, "cards", localCard.ID, localCard); err != nil {
			return Collection{}, 0, err
		}
		copiedCards++
	}
	return localUnit, copiedCards, nil
}

func buildAddPublicSectionResponse(alreadyAdded bool, course Course, section CourseSection, collections []Collection, copiedUnits, copiedCards int) addPublicSectionResponse {
	mappings := make([]publicSectionCollectionMapping, 0, len(collections))
	for _, c := range collections {
		mappings = append(mappings, publicSectionCollectionMapping{
			SourceID:     c.SourceID,
			CollectionID: c.ID,
			Name:         c.Name,
			UnitCode:     c.UnitCode,
			SortOrder:    c.SortOrder,
		})
	}
	return addPublicSectionResponse{
		AlreadyAdded: alreadyAdded,
		Course:       course,
		Section:      section,
		Collections:  collections,
		Mappings:     mappings,
		CopiedUnits:  copiedUnits,
		CopiedCards:  copiedCards,
	}
}

func putOwnerRecordTx(tx *sql.Tx, owner, kind, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", owner, kind, id, string(body)); err != nil {
		return err
	}
	// R13 v2 + 小尾巴二：公共目录复制到家庭的 courses/sections/collections/cards 均产生变更。
	_, _, err = recordSyncChangeTx(context.Background(), tx, owner, kind, id, body, "")
	return err
}

func saveCopyRequestIfNeededTx(tx *sql.Tx, owner, requestID string, resp addPublicSectionResponse) error {
	if requestID == "" {
		return nil
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO copy_requests(owner,request_id,body) VALUES(?,?,?)", owner, requestID, string(raw))
	return err
}

func findLocalCourseBySourceTx(tx *sql.Tx, owner, sourceID string) (Course, bool, error) {
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='courses' ORDER BY rowid", owner)
	if err != nil {
		return Course{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return Course{}, false, err
		}
		var c Course
		if json.Unmarshal([]byte(raw), &c) != nil {
			continue
		}
		if !c.Deleted && c.SourceID == sourceID {
			return c, true, nil
		}
	}
	return Course{}, false, rows.Err()
}

func findLocalSectionBySourceTx(tx *sql.Tx, owner, sourceID string) (CourseSection, bool, error) {
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='course_sections' ORDER BY rowid", owner)
	if err != nil {
		return CourseSection{}, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return CourseSection{}, false, err
		}
		var s CourseSection
		if json.Unmarshal([]byte(raw), &s) != nil {
			continue
		}
		if !s.Deleted && s.SourceID == sourceID {
			return s, true, nil
		}
	}
	return CourseSection{}, false, rows.Err()
}

func listPublicPublishedSectionCollectionsTx(tx *sql.Tx, sectionID string) ([]Collection, error) {
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner='@public' AND kind='collections' AND json_extract(body,'$.courseSectionId')=? ORDER BY rowid", sectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	units := []Collection{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c Collection
		if json.Unmarshal([]byte(raw), &c) != nil {
			continue
		}
		if c.Published && !c.Deleted && !c.Archived && c.CourseSectionID == sectionID {
			units = append(units, c)
		}
	}
	return units, rows.Err()
}

func listLocalSectionCollectionsTx(tx *sql.Tx, owner, sectionID string) ([]Collection, error) {
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='collections' AND json_extract(body,'$.courseSectionId')=? ORDER BY rowid", owner, sectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	units := []Collection{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c Collection
		if json.Unmarshal([]byte(raw), &c) != nil {
			continue
		}
		if !c.Deleted && c.CourseSectionID == sectionID {
			units = append(units, c)
		}
	}
	return units, rows.Err()
}

func listPublicCollectionCardsTx(tx *sql.Tx, collectionID string) ([]Card, error) {
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner='@public' AND kind='cards' AND json_extract(body,'$.collectionId')=? ORDER BY rowid", collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cards := []Card{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var card Card
		if json.Unmarshal([]byte(raw), &card) != nil || card.Deleted {
			continue
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

// Both receipt formats include the copied record's original source ID.
// Reading the binding from the response also supports pre-existing receipts.
func replayCopyReceipt(w http.ResponseWriter, tx *sql.Tx, owner, requestID, operation, source string) bool {
	if requestID == "" {
		return false
	}
	var previous string
	err := tx.QueryRow("SELECT body FROM copy_requests WHERE owner=? AND request_id=?", owner, requestID).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		http.Error(w, "读取复制回执失败", 500)
		return true
	}
	var parts map[string]json.RawMessage
	var record struct {
		SourceID string `json:"sourceId"`
	}
	if json.Unmarshal([]byte(previous), &parts) != nil ||
		json.Unmarshal(parts[operation], &record) != nil ||
		source == "" || record.SourceID != source {
		http.Error(w, "requestId 已用于其他复制请求", http.StatusConflict)
		return true
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write([]byte(previous))
	return true
}
