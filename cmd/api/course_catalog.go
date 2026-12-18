package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// Course 表示教材或课程目录顶层节点，按 owner 隔离存储在 user_records(kind='courses')。
type Course struct {
	Deleted     bool   `json:"deleted,omitempty"`
	Restore     bool   `json:"restore,omitempty"`
	SourceID    string `json:"sourceId,omitempty"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	Stage       string `json:"stage,omitempty"`
	SortOrder   int    `json:"sortOrder,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
}

// CourseSection 表示教材下的册次/分册节点，按 owner 隔离存储在 user_records(kind='course_sections')。
type CourseSection struct {
	Deleted     bool   `json:"deleted,omitempty"`
	Restore     bool   `json:"restore,omitempty"`
	SourceID    string `json:"sourceId,omitempty"`
	ID          string `json:"id"`
	CourseID    string `json:"courseId"`
	Name        string `json:"name"`
	Code        string `json:"code,omitempty"`
	Description string `json:"description,omitempty"`
	SortOrder   int    `json:"sortOrder"`
	Archived    bool   `json:"archived,omitempty"`
	Published   *bool  `json:"published,omitempty"` // nil preserves legacy public sections.
}

type courseCatalogSectionNode struct {
	CourseSection
	Collections []Collection `json:"collections"`
}

type courseCatalogCourseNode struct {
	Course
	Sections []courseCatalogSectionNode `json:"sections"`
}

type courseCatalogResponse struct {
	Courses               []courseCatalogCourseNode `json:"courses"`
	UnassignedCollections []Collection              `json:"unassignedCollections"`
}

type sectionCollectionItem struct {
	CollectionID string `json:"collectionId"`
	UnitCode     string `json:"unitCode,omitempty"`
	SortOrder    int    `json:"sortOrder"`
}

type batchAssignCollectionsRequest struct {
	Items   []sectionCollectionItem `json:"items"`
	Replace bool                    `json:"replace,omitempty"`
}

type batchRemoveCollectionsRequest struct {
	CollectionIDs []string `json:"collectionIds"`
}

type reorderSectionsRequest struct {
	SectionIDs []string `json:"sectionIds"`
}

func validateCourse(c *Course) error {
	c.ID = strings.TrimSpace(c.ID)
	c.SourceID = strings.TrimSpace(c.SourceID)
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.Publisher = strings.TrimSpace(c.Publisher)
	c.Stage = strings.TrimSpace(c.Stage)
	if c.ID == "" || len(c.ID) > 100 || len(c.SourceID) > 100 || c.Name == "" || len([]rune(c.Name)) > 80 || len([]rune(c.Description)) > 500 || len([]rune(c.Publisher)) > 80 || len([]rune(c.Stage)) > 80 || c.SortOrder < 0 {
		return errors.New("教材名称必填且不超过80字，简介不超过500字，排序不可为负")
	}
	return nil
}

func validateCourseSection(s *CourseSection) error {
	s.ID = strings.TrimSpace(s.ID)
	s.SourceID = strings.TrimSpace(s.SourceID)
	s.CourseID = strings.TrimSpace(s.CourseID)
	s.Name = strings.TrimSpace(s.Name)
	s.Code = strings.TrimSpace(s.Code)
	s.Description = strings.TrimSpace(s.Description)
	if s.ID == "" || len(s.ID) > 100 || len(s.SourceID) > 100 || s.CourseID == "" || len(s.CourseID) > 100 || s.Name == "" || len([]rune(s.Name)) > 80 || len([]rune(s.Code)) > 40 || len([]rune(s.Description)) > 500 || s.SortOrder < 0 {
		return errors.New("册次名称与所属教材必填，名称不超过80字，编码不超过40字，排序不可为负")
	}
	return nil
}

func (database *store) getUserRecord(kind, id string, value any) error {
	var body string
	if err := database.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind=? AND id=?", database.owner, kind, id).Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}

func (database *store) putUserRecordTx(tx *sql.Tx, kind, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", database.owner, kind, id, string(body)); err != nil {
		return err
	}
	// R13 v2 + 小尾巴二：courses/course_sections 同事务递增版本并记变更（body.deleted=true 时 op=delete）。
	_, _, err = recordSyncChangeTx(context.Background(), tx, database.owner, kind, id, body, "")
	return err
}

func (database *store) listUserRecords(kind string) ([]json.RawMessage, error) {
	return database.listUserRecordsWith(context.Background(), database.DB, kind)
}

// listUserRecordsContext 为纯读路径的 Context 变体（走读池）。
func (database *store) listUserRecordsContext(ctx context.Context, kind string) ([]json.RawMessage, error) {
	return database.listUserRecordsWith(ctx, database.reader(), kind)
}

func (database *store) listUserRecordsWith(ctx context.Context, db *sql.DB, kind string) ([]json.RawMessage, error) {
	rows, err := db.QueryContext(ctx, "SELECT body FROM user_records WHERE owner=? AND kind=? ORDER BY rowid", database.owner, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []json.RawMessage{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		values = append(values, json.RawMessage(body))
	}
	return values, rows.Err()
}

func (database *store) listCourses() ([]Course, error) {
	return database.listCoursesContext(context.Background())
}

// listCoursesContext 为纯读路径的 Context 变体（走读池）；旧签名仅作兼容包装。
func (database *store) listCoursesContext(ctx context.Context) ([]Course, error) {
	raws, err := database.listUserRecordsContext(ctx, "courses")
	if err != nil {
		return nil, err
	}
	courses := make([]Course, 0, len(raws))
	for _, raw := range raws {
		var c Course
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		courses = append(courses, c)
	}
	sort.Slice(courses, func(i, j int) bool {
		if courses[i].SortOrder != courses[j].SortOrder {
			return courses[i].SortOrder < courses[j].SortOrder
		}
		if courses[i].Name != courses[j].Name {
			return courses[i].Name < courses[j].Name
		}
		return courses[i].ID < courses[j].ID
	})
	return courses, nil
}

func (database *store) listCourseSections(courseID string) ([]CourseSection, error) {
	return database.listCourseSectionsContext(context.Background(), courseID)
}

// listCourseSectionsContext 为纯读路径的 Context 变体（走读池）。
func (database *store) listCourseSectionsContext(ctx context.Context, courseID string) ([]CourseSection, error) {
	raws, err := database.listUserRecordsContext(ctx, "course_sections")
	if err != nil {
		return nil, err
	}
	sections := make([]CourseSection, 0, len(raws))
	for _, raw := range raws {
		var s CourseSection
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		if courseID != "" && s.CourseID != courseID {
			continue
		}
		sections = append(sections, s)
	}
	sort.Slice(sections, func(i, j int) bool {
		if sections[i].CourseID != sections[j].CourseID {
			return sections[i].CourseID < sections[j].CourseID
		}
		if sections[i].SortOrder != sections[j].SortOrder {
			return sections[i].SortOrder < sections[j].SortOrder
		}
		if sections[i].Name != sections[j].Name {
			return sections[i].Name < sections[j].Name
		}
		return sections[i].ID < sections[j].ID
	})
	return sections, nil
}

func sortCollectionsInCatalog(items []Collection) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].SortOrder != items[j].SortOrder {
			return items[i].SortOrder < items[j].SortOrder
		}
		if items[i].UnitCode != items[j].UnitCode {
			return items[i].UnitCode < items[j].UnitCode
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
}

func (database *store) readCollectionTx(tx *sql.Tx, id string, value *Collection) error {
	if database.owner != "" {
		return readRecord(tx, database.owner, "collections", id, value)
	}
	var body string
	if err := tx.QueryRow("SELECT body FROM collections WHERE id=?", id).Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}

func (database *store) writeCollectionTx(tx *sql.Tx, c Collection) error {
	body, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if database.owner != "" {
		if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,'collections',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", database.owner, c.ID, string(body)); err != nil {
			return err
		}
		_, _, err = recordSyncChangeTx(context.Background(), tx, database.owner, "collections", c.ID, body, "")
		return err
	}
	_, err = tx.Exec("INSERT INTO collections(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", c.ID, string(body))
	return err
}

func (database *store) listCollectionsTx(tx *sql.Tx) ([]Collection, error) {
	var rows *sql.Rows
	var err error
	if database.owner != "" {
		rows, err = tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='collections' ORDER BY rowid", database.owner)
	} else {
		rows, err = tx.Query("SELECT body FROM collections ORDER BY rowid")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Collection{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var c Collection
		if err := json.Unmarshal([]byte(body), &c); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

// verifyActiveCourseSection 校验册次及其所属教材在同一 owner 下存在且未删除。
func (database *store) verifyActiveCourseSection(sectionID string) error {
	var section CourseSection
	if err := database.getUserRecord("course_sections", sectionID, &section); err != nil || section.Deleted {
		return errors.New("所属册次不存在或已删除")
	}
	var course Course
	if err := database.getUserRecord("courses", section.CourseID, &course); err != nil || course.Deleted {
		return errors.New("所属教材不存在或已删除")
	}
	return nil
}

func (database *store) verifyActiveCourseSectionTx(tx *sql.Tx, sectionID string) (CourseSection, error) {
	var section CourseSection
	if err := readRecord(tx, database.owner, "course_sections", sectionID, &section); err != nil || section.Deleted {
		return section, errors.New("所属册次不存在或已删除")
	}
	var course Course
	if err := readRecord(tx, database.owner, "courses", section.CourseID, &course); err != nil || course.Deleted {
		return section, errors.New("所属教材不存在或已删除")
	}
	return section, nil
}

// detachCollectionsFromSectionsTx 将指定册次集合下的所有卡片库解除目录关联，保留卡片库与卡片不变，并返回实际解绑数量。
func (database *store) detachCollectionsFromSectionsTx(tx *sql.Tx, sectionIDs map[string]bool) (int, error) {
	if len(sectionIDs) == 0 {
		return 0, nil
	}
	collections, err := database.listCollectionsTx(tx)
	if err != nil {
		return 0, err
	}
	detached := 0
	for _, c := range collections {
		if sectionIDs[c.CourseSectionID] {
			c.CourseSectionID = ""
			c.UnitCode = ""
			c.SortOrder = 0
			if err := database.writeCollectionTx(tx, c); err != nil {
				return 0, err
			}
			detached++
		}
	}
	return detached, nil
}

// deleteCourseSectionTx 标记册次为已删除，并解除其下所有卡片库的挂接，保留卡片库与卡片。
func (database *store) deleteCourseSectionTx(tx *sql.Tx, section CourseSection) (int, error) {
	section.Deleted = true
	section.Restore = false
	if err := database.putUserRecordTx(tx, "course_sections", section.ID, section); err != nil {
		return 0, err
	}
	return database.detachCollectionsFromSectionsTx(tx, map[string]bool{section.ID: true})
}

// deleteCourseTx 标记教材及其下册次为已删除，并解除所有卡片库的目录挂接，保留卡片库与卡片。
func (database *store) deleteCourseTx(tx *sql.Tx, course Course) (int, int, error) {
	course.Deleted = true
	course.Restore = false
	if err := database.putUserRecordTx(tx, "courses", course.ID, course); err != nil {
		return 0, 0, err
	}
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='course_sections' ORDER BY rowid", database.owner)
	if err != nil {
		return 0, 0, err
	}
	sections := []CourseSection{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			rows.Close()
			return 0, 0, err
		}
		var s CourseSection
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if s.CourseID == course.ID {
			sections = append(sections, s)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	sectionIDs := map[string]bool{}
	deletedSections := 0
	for _, s := range sections {
		sectionIDs[s.ID] = true
		if !s.Deleted {
			s.Deleted = true
			s.Restore = false
			if err := database.putUserRecordTx(tx, "course_sections", s.ID, s); err != nil {
				return 0, 0, err
			}
			deletedSections++
		}
	}
	detached, err := database.detachCollectionsFromSectionsTx(tx, sectionIDs)
	return deletedSections, detached, err
}

func (database *store) courseCatalogRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/courses", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		courses, err := database.listCoursesContext(r.Context())
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		writeJSON(w, 200, courses)
	})

	mux.HandleFunc("POST /api/courses", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		var c Course
		if readJSON(w, r, &c) != nil {
			http.Error(w, "教材格式无效", 400)
			return
		}
		if err := validateCourse(&c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var previous Course
		previousExists := database.getUserRecord("courses", c.ID, &previous) == nil
		if previousExists && previous.Deleted && !c.Deleted && !c.Restore {
			writeJSON(w, 200, previous)
			return
		}
		c.Restore = false
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		defer tx.Rollback()
		var deletedSections, detachedCollections int
		if c.Deleted {
			deletedSections, detachedCollections, err = database.deleteCourseTx(tx, c)
			if err != nil {
				http.Error(w, "删除失败", 500)
				return
			}
		} else {
			if err := database.putUserRecordTx(tx, "courses", c.ID, c); err != nil {
				http.Error(w, "保存失败", 500)
				return
			}
		}
		if actor, ok := auditActorFromRequest(r); ok {
			if entry, changed := buildCourseAuditEntry(actor, database.owner, previous, previousExists, c, deletedSections, detachedCollections); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(w, "保存失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		writeJSON(w, 200, c)
	})

	mux.HandleFunc("DELETE /api/courses/{id}", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		id := strings.TrimSpace(r.PathValue("id"))
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var c Course
		if err := database.getUserRecord("courses", id, &c); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "教材不存在", 404)
				return
			}
			http.Error(w, "读取失败", 500)
			return
		}
		previous := c
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		defer tx.Rollback()
		deletedSections, detachedCollections, err := database.deleteCourseTx(tx, c)
		if err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		c.Deleted = true
		c.Restore = false
		if actor, ok := auditActorFromRequest(r); ok {
			if entry, changed := buildCourseAuditEntry(actor, database.owner, previous, true, c, deletedSections, detachedCollections); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(w, "删除失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		writeJSON(w, 200, c)
	})

	mux.HandleFunc("POST /api/courses/{id}/sections/reorder", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		courseID := strings.TrimSpace(r.PathValue("id"))
		var input reorderSectionsRequest
		if readJSON(w, r, &input) != nil || len(input.SectionIDs) == 0 {
			http.Error(w, "重排请求无效", 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "重排失败", 500)
			return
		}
		defer tx.Rollback()
		var course Course
		if err := readRecord(tx, database.owner, "courses", courseID, &course); err != nil || course.Deleted {
			http.Error(w, "教材不存在或已删除", 400)
			return
		}
		seen := map[string]bool{}
		updated := make([]CourseSection, 0, len(input.SectionIDs))
		changedSectionIDs := make([]string, 0)
		for index, sectionID := range input.SectionIDs {
			sectionID = strings.TrimSpace(sectionID)
			if sectionID == "" || seen[sectionID] {
				http.Error(w, "册次列表包含空值或重复项", 400)
				return
			}
			seen[sectionID] = true
			var s CourseSection
			if err := readRecord(tx, database.owner, "course_sections", sectionID, &s); err != nil || s.Deleted || s.CourseID != courseID {
				http.Error(w, "册次不存在或不属于该教材", 400)
				return
			}
			if s.SortOrder != index {
				changedSectionIDs = append(changedSectionIDs, s.ID)
			}
			s.SortOrder = index
			if err := database.putUserRecordTx(tx, "course_sections", s.ID, s); err != nil {
				http.Error(w, "重排失败", 500)
				return
			}
			updated = append(updated, s)
		}
		if len(changedSectionIDs) > 0 {
			if actor, ok := auditActorFromRequest(r); ok {
				label := "个人教材"
				summary := fmt.Sprintf("调整个人教材册次排序（变动 %d 个册次）", len(changedSectionIDs))
				if database.owner == "@public" {
					label = truncateAuditText(course.Name, 80)
					summary = fmt.Sprintf("调整公共教材「%s」册次排序（变动 %d 个册次）", label, len(changedSectionIDs))
				}
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          auditAreaForOwner(database.owner, actor),
					Module:        "textbooks",
					Action:        "reorder",
					TargetType:    "course",
					TargetID:      course.ID,
					TargetLabel:   label,
					Summary:       summary,
					ChangedFields: []string{"sortOrder"},
					Details: map[string]any{
						"affectedCount": len(changedSectionIDs),
						"sectionIds":    limitedIDList(changedSectionIDs, 50),
					},
				}); err != nil {
					http.Error(w, "重排失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "重排失败", 500)
			return
		}
		writeJSON(w, 200, updated)
	})

	mux.HandleFunc("GET /api/course-sections", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		sections, err := database.listCourseSectionsContext(r.Context(), strings.TrimSpace(r.URL.Query().Get("courseId")))
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		writeJSON(w, 200, sections)
	})

	mux.HandleFunc("POST /api/course-sections", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		var s CourseSection
		if readJSON(w, r, &s) != nil {
			http.Error(w, "册次格式无效", 400)
			return
		}
		if err := validateCourseSection(&s); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var previous CourseSection
		previousExists := database.getUserRecord("course_sections", s.ID, &previous) == nil
		if previousExists && previous.Deleted && !s.Deleted && !s.Restore {
			writeJSON(w, 200, previous)
			return
		}
		if database.owner == "@public" && s.Published == nil {
			s.Published = previous.Published
		}
		s.Restore = false
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		defer tx.Rollback()
		var detachedCollections int
		if s.Deleted {
			detachedCollections, err = database.deleteCourseSectionTx(tx, s)
			if err != nil {
				http.Error(w, "删除失败", 500)
				return
			}
		} else {
			var course Course
			if err := readRecord(tx, database.owner, "courses", s.CourseID, &course); err != nil || course.Deleted {
				http.Error(w, "所属教材不存在或已删除", 400)
				return
			}
			if database.owner == "@public" && s.Published != nil && *s.Published && (previous.Published == nil || !*previous.Published) {
				if s.Archived || course.Archived {
					http.Error(w, "归档教材或册次无法发布", 400)
					return
				}
				units, err := listPublicPublishedSectionCollectionsTx(tx, s.ID)
				if err != nil {
					http.Error(w, "读取公共单元失败", 500)
					return
				}
				if len(units) == 0 {
					http.Error(w, "发布前请至少加入一个已发布的公共卡片库", 400)
					return
				}
			}
			if err := database.putUserRecordTx(tx, "course_sections", s.ID, s); err != nil {
				http.Error(w, "保存失败", 500)
				return
			}
		}
		if actor, ok := auditActorFromRequest(r); ok {
			if entry, changed := buildCourseSectionAuditEntry(actor, database.owner, previous, previousExists, s, detachedCollections); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(w, "保存失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		writeJSON(w, 200, s)
	})

	mux.HandleFunc("DELETE /api/course-sections/{id}", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		id := strings.TrimSpace(r.PathValue("id"))
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var s CourseSection
		if err := database.getUserRecord("course_sections", id, &s); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Error(w, "册次不存在", 404)
				return
			}
			http.Error(w, "读取失败", 500)
			return
		}
		previous := s
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		defer tx.Rollback()
		detachedCollections, err := database.deleteCourseSectionTx(tx, s)
		if err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		s.Deleted = true
		s.Restore = false
		if actor, ok := auditActorFromRequest(r); ok {
			if entry, changed := buildCourseSectionAuditEntry(actor, database.owner, previous, true, s, detachedCollections); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(w, "删除失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "删除失败", 500)
			return
		}
		writeJSON(w, 200, s)
	})

	mux.HandleFunc("POST /api/course-sections/{id}/collections", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		sectionID := strings.TrimSpace(r.PathValue("id"))
		var input batchAssignCollectionsRequest
		if readJSON(w, r, &input) != nil {
			http.Error(w, "批量挂接请求无效", 400)
			return
		}
		if !input.Replace && len(input.Items) == 0 {
			http.Error(w, "请提供要挂接的卡片库列表", 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		defer tx.Rollback()
		section, err := database.verifyActiveCourseSectionTx(tx, sectionID)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		seen := map[string]bool{}
		toSave := make([]Collection, 0, len(input.Items))
		changedAssignedIDs := make([]string, 0)
		for _, item := range input.Items {
			colID := strings.TrimSpace(item.CollectionID)
			unitCode := strings.TrimSpace(item.UnitCode)
			if colID == "" || len(colID) > 100 || seen[colID] || len([]rune(unitCode)) > 40 || item.SortOrder < 0 {
				http.Error(w, "卡片库挂接项无效或存在重复", 400)
				return
			}
			seen[colID] = true
			var c Collection
			if err := database.readCollectionTx(tx, colID, &c); err != nil || c.Deleted {
				http.Error(w, "卡片库不存在或已删除", 400)
				return
			}
			if c.CourseSectionID != sectionID || c.UnitCode != unitCode || c.SortOrder != item.SortOrder {
				changedAssignedIDs = append(changedAssignedIDs, c.ID)
			}
			c.CourseSectionID = sectionID
			c.UnitCode = unitCode
			c.SortOrder = item.SortOrder
			toSave = append(toSave, c)
		}
		removedIDs := make([]string, 0)
		if input.Replace {
			existing, err := database.listCollectionsTx(tx)
			if err != nil {
				http.Error(w, "保存失败", 500)
				return
			}
			for _, c := range existing {
				if c.CourseSectionID == sectionID && !seen[c.ID] {
					c.CourseSectionID = ""
					c.UnitCode = ""
					c.SortOrder = 0
					if err := database.writeCollectionTx(tx, c); err != nil {
						http.Error(w, "保存失败", 500)
						return
					}
					removedIDs = append(removedIDs, c.ID)
				}
			}
		}
		for _, c := range toSave {
			if err := database.writeCollectionTx(tx, c); err != nil {
				http.Error(w, "保存失败", 500)
				return
			}
		}
		if len(changedAssignedIDs) > 0 || len(removedIDs) > 0 {
			if actor, ok := auditActorFromRequest(r); ok {
				label := "个人册次"
				summary := fmt.Sprintf("更新个人册次卡片库挂接（变更 %d，移出 %d）", len(changedAssignedIDs), len(removedIDs))
				if database.owner == "@public" {
					label = truncateAuditText(section.Name, 80)
					summary = fmt.Sprintf("更新公共册次「%s」卡片库挂接（变更 %d，移出 %d）", label, len(changedAssignedIDs), len(removedIDs))
				}
				details := map[string]any{
					"replace":       input.Replace,
					"assignedCount": len(changedAssignedIDs),
					"removedCount":  len(removedIDs),
				}
				if len(changedAssignedIDs) > 0 {
					details["assignedCollectionIds"] = limitedIDList(changedAssignedIDs, 50)
				}
				if len(removedIDs) > 0 {
					details["removedCollectionIds"] = limitedIDList(removedIDs, 50)
				}
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          auditAreaForOwner(database.owner, actor),
					Module:        "textbooks",
					Action:        "assign",
					TargetType:    "course_section",
					TargetID:      sectionID,
					TargetLabel:   label,
					Summary:       summary,
					ChangedFields: []string{"courseSectionId", "unitCode", "sortOrder"},
					Details:       details,
				}); err != nil {
					http.Error(w, "保存失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "保存失败", 500)
			return
		}
		sortCollectionsInCatalog(toSave)
		writeJSON(w, 200, toSave)
	})

	mux.HandleFunc("POST /api/course-sections/{id}/collections/remove", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		sectionID := strings.TrimSpace(r.PathValue("id"))
		var input batchRemoveCollectionsRequest
		if readJSON(w, r, &input) != nil || len(input.CollectionIDs) == 0 {
			http.Error(w, "移出请求无效", 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		tx, err := database.Begin()
		if err != nil {
			http.Error(w, "移出失败", 500)
			return
		}
		defer tx.Rollback()
		var section CourseSection
		if err := readRecord(tx, database.owner, "course_sections", sectionID, &section); err != nil {
			http.Error(w, "所属册次不存在", 400)
			return
		}
		seen := map[string]bool{}
		removed := make([]Collection, 0, len(input.CollectionIDs))
		for _, colID := range input.CollectionIDs {
			colID = strings.TrimSpace(colID)
			if colID == "" || seen[colID] {
				http.Error(w, "卡片库列表包含空值或重复项", 400)
				return
			}
			seen[colID] = true
			var c Collection
			if err := database.readCollectionTx(tx, colID, &c); err != nil || c.Deleted || c.CourseSectionID != sectionID {
				http.Error(w, "卡片库不存在或不属于该册次", 400)
				return
			}
			c.CourseSectionID = ""
			c.UnitCode = ""
			c.SortOrder = 0
			if err := database.writeCollectionTx(tx, c); err != nil {
				http.Error(w, "移出失败", 500)
				return
			}
			removed = append(removed, c)
		}
		removedIDs := make([]string, 0, len(removed))
		for _, c := range removed {
			removedIDs = append(removedIDs, c.ID)
		}
		if len(removedIDs) > 0 {
			if actor, ok := auditActorFromRequest(r); ok {
				label := "个人册次"
				summary := fmt.Sprintf("从个人册次移出 %d 个卡片库", len(removedIDs))
				if database.owner == "@public" {
					label = truncateAuditText(section.Name, 80)
					summary = fmt.Sprintf("从公共册次「%s」移出 %d 个卡片库", label, len(removedIDs))
				}
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          auditAreaForOwner(database.owner, actor),
					Module:        "textbooks",
					Action:        "remove",
					TargetType:    "course_section",
					TargetID:      sectionID,
					TargetLabel:   label,
					Summary:       summary,
					ChangedFields: []string{"courseSectionId", "unitCode", "sortOrder"},
					Details: map[string]any{
						"removedCount":         len(removedIDs),
						"removedCollectionIds": limitedIDList(removedIDs, 50),
					},
				}); err != nil {
					http.Error(w, "移出失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "移出失败", 500)
			return
		}
		writeJSON(w, 200, removed)
	})

	mux.HandleFunc("GET /api/course-catalog", func(w http.ResponseWriter, r *http.Request) {
		database := database.forRequest(r)
		courses, err := database.listCoursesContext(r.Context())
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		sections, err := database.listCourseSectionsContext(r.Context(), "")
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		rawCollections, err := database.listRead(r.Context(), "collections")
		if err != nil {
			http.Error(w, "读取失败", 500)
			return
		}
		collectionsBySection := map[string][]Collection{}
		unassigned := []Collection{}
		activeSectionIDs := map[string]bool{}
		activeCourseIDs := map[string]bool{}
		for _, c := range courses {
			if !c.Deleted {
				activeCourseIDs[c.ID] = true
			}
		}
		for _, s := range sections {
			if !s.Deleted && activeCourseIDs[s.CourseID] {
				activeSectionIDs[s.ID] = true
			}
		}
		for _, raw := range rawCollections {
			var col Collection
			if err := json.Unmarshal(raw, &col); err != nil {
				http.Error(w, "读取失败", 500)
				return
			}
			if col.Deleted {
				continue
			}
			if col.CourseSectionID != "" && activeSectionIDs[col.CourseSectionID] {
				collectionsBySection[col.CourseSectionID] = append(collectionsBySection[col.CourseSectionID], col)
			} else {
				unassigned = append(unassigned, col)
			}
		}
		sectionsByCourse := map[string][]courseCatalogSectionNode{}
		for _, s := range sections {
			if s.Deleted || !activeCourseIDs[s.CourseID] {
				continue
			}
			cols := collectionsBySection[s.ID]
			if cols == nil {
				cols = []Collection{}
			} else {
				sortCollectionsInCatalog(cols)
			}
			sectionsByCourse[s.CourseID] = append(sectionsByCourse[s.CourseID], courseCatalogSectionNode{
				CourseSection: s,
				Collections:   cols,
			})
		}
		result := courseCatalogResponse{
			Courses:               make([]courseCatalogCourseNode, 0, len(courses)),
			UnassignedCollections: unassigned,
		}
		sortCollectionsInCatalog(result.UnassignedCollections)
		for _, c := range courses {
			if c.Deleted {
				continue
			}
			secs := sectionsByCourse[c.ID]
			if secs == nil {
				secs = []courseCatalogSectionNode{}
			}
			result.Courses = append(result.Courses, courseCatalogCourseNode{
				Course:   c,
				Sections: secs,
			})
		}
		writeJSON(w, 200, result)
	})
}

func isAllowedPublicAdminTail(tail string) bool {
	if tail == "cards" || tail == "collections" || tail == "courses" || tail == "course-sections" || tail == "course-catalog" {
		return true
	}
	if strings.Contains(tail, "..") {
		return false
	}
	return strings.HasPrefix(tail, "courses/") || strings.HasPrefix(tail, "course-sections/")
}
