package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

const importLimit = 5000
const importFileLimit = 2 << 20

var importHeaders = []string{"卡片库", "类型", "英文", "中文", "音标", "例句", "例句中文", "其他答案", "教材名称", "册次名称", "单元编号", "单元排序"}
var importExamples = [][]string{
	{"Unit 1", "单词", "apple", "苹果", "/ˈæp.əl/", "I eat an apple every day.", "我每天吃一个苹果。", "", "人教 PEP", "三年级上册", "U1", "1"},
	{"Unit 1", "句子", "I like reading books.", "我喜欢读书。", "", "", "", "I enjoy reading books.", "人教 PEP", "三年级上册", "U1", "1"},
}

type importInput struct {
	DuplicatePolicy string `json:"duplicatePolicy"`
	Format          string `json:"format"`
	Data            []byte `json:"data"`
	Target          string `json:"target"`
	CollectionID    string `json:"collectionId"`
	PreviewHash     string `json:"previewHash"`
	RequestID       string `json:"requestId"`
}
type importIssue struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}
type importRow struct {
	Reason     string `json:"reason,omitempty"`
	Previous   *Card  `json:"previous,omitempty"`
	IPASource  string `json:"ipaSource,omitempty"`
	Line       int    `json:"line"`
	Course     string `json:"course,omitempty"`
	Section    string `json:"section,omitempty"`
	UnitCode   string `json:"unitCode,omitempty"`
	SortOrder  int    `json:"sortOrder,omitempty"`
	Path       string `json:"path,omitempty"`
	Collection string `json:"collection"`
	Card       Card   `json:"card"`
	Status     string `json:"status"`
}
type importGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	New         bool   `json:"new"`
	CourseID    string `json:"courseId,omitempty"`
	CourseName  string `json:"courseName,omitempty"`
	CourseNew   bool   `json:"courseNew,omitempty"`
	SectionID   string `json:"sectionId,omitempty"`
	SectionName string `json:"sectionName,omitempty"`
	SectionNew  bool   `json:"sectionNew,omitempty"`
	UnitCode    string `json:"unitCode,omitempty"`
	SortOrder   int    `json:"sortOrder,omitempty"`
	Path        string `json:"path,omitempty"`
}
type importPlan struct {
	Policy              string        `json:"policy"`
	Updated             int           `json:"updated"`
	Rows                []importRow   `json:"rows"`
	Groups              []importGroup `json:"groups"`
	Errors              []importIssue `json:"errors"`
	Added               int           `json:"added"`
	Skipped             int           `json:"skipped"`
	IPAFilled           int           `json:"ipaFilled"`
	IPAMissing          int           `json:"ipaMissing"`
	DictionaryAvailable bool          `json:"dictionaryAvailable"`
	NewCourses          int           `json:"newCourses,omitempty"`
	NewSections         int           `json:"newSections,omitempty"`
	NewCollections      int           `json:"newCollections"`
	Hash                string        `json:"hash"`
}
type importResult struct {
	Updated        int      `json:"updated"`
	Added          int      `json:"added"`
	Skipped        int      `json:"skipped"`
	NewCourses     int      `json:"newCourses,omitempty"`
	NewSections    int      `json:"newSections,omitempty"`
	NewCollections int      `json:"newCollections"`
	CollectionIDs  []string `json:"collectionIds"`
}
type sheetRow struct {
	line   int
	values []string
}

// Parse without evaluating spreadsheet formulas or creating any records.
func readImportFile(input importInput) ([]sheetRow, error) {
	if len(input.Data) == 0 || len(input.Data) > importFileLimit {
		return nil, errors.New("请选择不超过 2 MB 的模板文件")
	}
	rows := []sheetRow{}
	switch input.Format {
	case "csv":
		if !utf8.Valid(input.Data) {
			return nil, errors.New("CSV 编码无效，请另存为 CSV UTF-8 后重试")
		}
		r := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(input.Data), "\ufeff")))
		r.FieldsPerRecord = -1
		for {
			values, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("CSV 格式无效：%v", err)
			}
			line, _ := r.FieldPos(0)
			for i, value := range values {
				if len(value) > 1 && value[0] == '\'' && csvTextPrefix(value[1:]) {
					values[i] = value[1:]
				}
			}
			rows = append(rows, sheetRow{line, values})
			if len(rows) > importLimit+1 {
				return nil, fmt.Errorf("每次最多导入 %d 张卡片", importLimit)
			}
		}
	case "xlsx":
		f, err := excelize.OpenReader(bytes.NewReader(input.Data), excelize.Options{UnzipSizeLimit: 16 << 20, UnzipXMLSizeLimit: 4 << 20})
		if err != nil {
			return nil, errors.New("无法读取 Excel，请使用未加密的 .xlsx 模板")
		}
		defer f.Close()
		sheet := "卡片"
		if i, _ := f.GetSheetIndex(sheet); i < 0 {
			sheet = f.GetSheetName(0)
		}
		iterator, err := f.Rows(sheet)
		if err != nil {
			return nil, errors.New("Excel 中没有可读取的卡片工作表")
		}
		defer iterator.Close()
		line := 0
		for iterator.Next() {
			line++
			if line > importLimit+1 {
				return nil, fmt.Errorf("每次最多导入 %d 张卡片，请移除多余的空白行", importLimit)
			}
			values, err := iterator.Columns()
			if err != nil || len(values) > 32 {
				return nil, fmt.Errorf("第 %d 行无法读取或列数过多", line)
			}
			for col := range values {
				cell, _ := excelize.CoordinatesToCellName(col+1, line)
				formula, err := f.GetCellFormula(sheet, cell)
				if err != nil || formula != "" {
					return nil, fmt.Errorf("第 %d 行包含公式，请粘贴为纯文本后导入", line)
				}
			}
			rows = append(rows, sheetRow{line, values})
		}
		if err := iterator.Error(); err != nil {
			return nil, errors.New("Excel 工作表读取失败")
		}
	default:
		return nil, errors.New("仅支持 .xlsx 和 UTF-8 CSV 模板")
	}
	if len(rows) < 2 {
		return nil, errors.New("模板中还没有卡片，请保留表头并填写数据")
	}
	return rows, nil
}

func importCardKey(c Card) string {
	b, _ := json.Marshal([]string{c.CollectionID, c.Type, normalizeAnswer(c.Word)})
	return string(b)
}

func buildImportPlan(ctx context.Context, tx *sql.Tx, owner string, input importInput, rows []sheetRow, dict *dictionary) (importPlan, error) {
	policy := input.DuplicatePolicy
	if policy == "" {
		policy = "keep"
	}
	p := importPlan{Policy: policy, Rows: []importRow{}, Groups: []importGroup{}, Errors: []importIssue{}, DictionaryAvailable: dict != nil}
	issue := func(line int, message string) {
		if len(p.Errors) < 100 {
			p.Errors = append(p.Errors, importIssue{line, message})
		}
	}
	columns := map[string]int{}
	allowed := map[string]bool{}
	for _, h := range importHeaders {
		allowed[h] = true
	}
	for i, name := range rows[0].values {
		name = strings.TrimSpace(strings.TrimPrefix(name, "\ufeff"))
		if !allowed[name] {
			issue(rows[0].line, "无法识别的列名："+name+"，请使用下载的模板表头")
		} else if _, exists := columns[name]; exists {
			issue(rows[0].line, "表头重复："+name)
		}
		columns[name] = i
	}
	for _, name := range []string{"类型", "英文", "中文"} {
		if _, exists := columns[name]; !exists {
			issue(rows[0].line, "缺少必填列："+name)
		}
	}
	if len(p.Errors) > 0 {
		return p, nil
	}
	existingCourses := map[string][]Course{}
	courseByID := map[string]Course{}
	existingSections := map[string][]CourseSection{}
	sectionByID := map[string]CourseSection{}
	existingGroups := map[string][]Collection{}
	existingSectionGroups := map[string][]Collection{}
	byID := map[string]Collection{}
	existing := map[string][]Card{}
	maxCardSortOrder := map[string]int{}
	stored, err := tx.Query("SELECT kind,body FROM user_records WHERE owner=? AND kind IN ('courses','course_sections','collections','cards') ORDER BY id", owner)
	if err != nil {
		return p, err
	}
	for stored.Next() {
		var kind, body string
		if err := stored.Scan(&kind, &body); err != nil {
			stored.Close()
			return p, err
		}
		switch kind {
		case "courses":
			var c Course
			if err := json.Unmarshal([]byte(body), &c); err != nil {
				stored.Close()
				return p, err
			}
			courseByID[c.ID] = c
			if !c.Deleted && !c.Archived {
				existingCourses[c.Name] = append(existingCourses[c.Name], c)
			}
		case "course_sections":
			var s CourseSection
			if err := json.Unmarshal([]byte(body), &s); err != nil {
				stored.Close()
				return p, err
			}
			sectionByID[s.ID] = s
			if !s.Deleted && !s.Archived {
				key := s.CourseID + "\x00" + s.Name
				existingSections[key] = append(existingSections[key], s)
			}
		case "collections":
			var c Collection
			if err := json.Unmarshal([]byte(body), &c); err != nil {
				stored.Close()
				return p, err
			}
			byID[c.ID] = c
			if !c.Deleted && !c.Archived {
				existingGroups[c.Name] = append(existingGroups[c.Name], c)
				if c.CourseSectionID != "" {
					key := c.CourseSectionID + "\x00" + c.Name
					existingSectionGroups[key] = append(existingSectionGroups[key], c)
				}
			}
		default:
			var c Card
			if err := json.Unmarshal([]byte(body), &c); err != nil {
				stored.Close()
				return p, err
			}
			if !c.Deleted {
				existing[importCardKey(c)] = append(existing[importCardKey(c)], c)
				if c.SortOrder > maxCardSortOrder[c.CollectionID] {
					maxCardSortOrder[c.CollectionID] = c.SortOrder
				}
			}
		}
	}
	err = stored.Err()
	stored.Close()
	if err != nil {
		return p, err
	}
	if input.CollectionID != "" {
		c, exists := byID[input.CollectionID]
		if !exists || c.Deleted || c.Archived {
			issue(0, "目标卡片库不存在、已删除或已归档，请重新选择")
			return p, nil
		}
	}
	courseUsed := map[string]bool{}
	sectionUsed := map[string]bool{}
	groupUsed := map[string]bool{}
	fileSeen := map[string]bool{}
	nextCardSortOrder := map[string]int{}
	for _, row := range rows[1:] {
		if strings.TrimSpace(strings.Join(row.values, "")) == "" {
			continue
		}
		if len(row.values) > len(rows[0].values) {
			issue(row.line, "数据列数超过表头，请检查多余的逗号或列")
			continue
		}
		get := func(key string) string {
			i, exists := columns[key]
			if !exists || i >= len(row.values) {
				return ""
			}
			return strings.TrimSpace(row.values[i])
		}
		kind := get("类型")
		if kind == "单词" {
			kind = "word"
		} else if kind == "句子" {
			kind = "sentence"
		}
		c := Card{ID: "validation", Type: kind, Word: get("英文"), Meaning: get("中文"), IPA: get("音标"), Example: get("例句"), Translation: get("例句中文"), Answers: []string{}, Emoji: "✨"}
		if kind == "sentence" {
			c.Emoji = "💬"
		}
		for _, answer := range strings.Split(strings.ReplaceAll(get("其他答案"), "\r\n", "\n"), "\n") {
			if answer = strings.TrimSpace(answer); answer != "" {
				c.Answers = append(c.Answers, answer)
			}
		}
		if err := validateCard(&c); err != nil {
			issue(row.line, err.Error()+"；类型请填写“单词”或“句子”")
			continue
		}
		if len([]rune(c.IPA)) > 300 {
			issue(row.line, "音标不超过 300 字符")
			continue
		}
		courseName := get("教材名称")
		sectionName := get("册次名称")
		unitCode := get("单元编号")
		sortOrderRaw := get("单元排序")
		cardSortOrderRaw := get("卡片排序")
		if len([]rune(unitCode)) > 40 {
			issue(row.line, "单元编号不超过 40 字")
			continue
		}
		sortOrder := 0
		if sortOrderRaw != "" {
			parsedOrder, convErr := strconv.Atoi(sortOrderRaw)
			if convErr != nil || parsedOrder < 0 {
				issue(row.line, "单元排序必须为非负整数")
				continue
			}
			sortOrder = parsedOrder
		}
		cardSortOrder := 0
		if cardSortOrderRaw != "" {
			parsedCardOrder, convErr := strconv.Atoi(cardSortOrderRaw)
			if convErr != nil || parsedCardOrder < 0 {
				issue(row.line, "卡片排序必须为非负整数")
				continue
			}
			cardSortOrder = parsedCardOrder
		}
		c.ID = ""
		g := importGroup{}
		if input.CollectionID != "" {
			group := byID[input.CollectionID]
			g.ID, g.Name = group.ID, group.Name
			g.UnitCode, g.SortOrder = group.UnitCode, group.SortOrder
			g.Path = group.Name
			if group.CourseSectionID != "" {
				if sec, ok := sectionByID[group.CourseSectionID]; ok && !sec.Deleted {
					g.SectionID, g.SectionName = sec.ID, sec.Name
					if crs, ok := courseByID[sec.CourseID]; ok && !crs.Deleted {
						g.CourseID, g.CourseName = crs.ID, crs.Name
						g.Path = crs.Name + " / " + sec.Name + " / " + group.Name
					} else {
						g.Path = sec.Name + " / " + group.Name
					}
				}
			}
		} else {
			g.Name = get("卡片库")
			check := Collection{ID: "validation", Name: g.Name, UnitCode: unitCode, SortOrder: sortOrder}
			if validateCollection(&check) != nil {
				issue(row.line, "请填写卡片库名称（不超过 80 字），或选择已有卡片库")
				continue
			}
			g.UnitCode = unitCode
			g.SortOrder = sortOrder
			if courseName != "" || sectionName != "" {
				if courseName == "" || sectionName == "" {
					issue(row.line, "教材名称和册次名称必须同时填写")
					continue
				}
				courseCheck := Course{ID: "validation", Name: courseName}
				if validateCourse(&courseCheck) != nil {
					issue(row.line, "教材名称不超过 80 字")
					continue
				}
				sectionCheck := CourseSection{ID: "validation", CourseID: "validation", Name: sectionName}
				if validateCourseSection(&sectionCheck) != nil {
					issue(row.line, "册次名称不超过 80 字")
					continue
				}
				g.CourseName = courseName
				g.SectionName = sectionName
				// 1. 匹配或新建教材
				courseMatches := existingCourses[courseName]
				if len(courseMatches) > 1 {
					issue(row.line, "存在多个同名教材“"+courseName+"”，请先整理后再导入")
					continue
				}
				if len(courseMatches) == 1 {
					g.CourseID = courseMatches[0].ID
				} else {
					g.CourseNew = true
					g.CourseID = "new-course:" + courseName
				}
				// 2. 在教材下匹配或新建册次
				if g.CourseNew {
					g.SectionNew = true
					g.SectionID = "new-section:" + g.CourseID + "\x00" + sectionName
				} else {
					sectionMatches := existingSections[g.CourseID+"\x00"+sectionName]
					if len(sectionMatches) > 1 {
						issue(row.line, "教材“"+courseName+"”下存在多个同名册次“"+sectionName+"”，请先整理后再导入")
						continue
					}
					if len(sectionMatches) == 1 {
						g.SectionID = sectionMatches[0].ID
					} else {
						g.SectionNew = true
						g.SectionID = "new-section:" + g.CourseID + "\x00" + sectionName
					}
				}
				// 3. 在同一 owner + 教材 + 册次范围内匹配或新建单元卡片库
				if g.SectionNew {
					g.New = true
					g.ID = "new-col:" + g.SectionID + "\x00" + g.Name
				} else {
					colMatches := existingSectionGroups[g.SectionID+"\x00"+g.Name]
					if len(colMatches) > 1 {
						issue(row.line, "册次“"+courseName+" / "+sectionName+"”下存在多个同名卡片库“"+g.Name+"”，请在导入面板中选择具体卡片库")
						continue
					}
					if len(colMatches) == 1 {
						g.ID = colMatches[0].ID
					} else {
						g.New = true
						g.ID = "new-col:" + g.SectionID + "\x00" + g.Name
					}
				}
				g.Path = courseName + " / " + sectionName + " / " + g.Name
			} else {
				// 向下兼容旧模板：未填教材与册次时按原有逻辑匹配卡片库
				matches := existingGroups[g.Name]
				if len(matches) > 1 {
					issue(row.line, "存在多个同名卡片库“"+g.Name+"”，请在导入面板中选择具体卡片库")
					continue
				}
				if len(matches) == 1 {
					g.ID = matches[0].ID
					if matches[0].CourseSectionID != "" {
						if sec, ok := sectionByID[matches[0].CourseSectionID]; ok && !sec.Deleted {
							g.SectionID, g.SectionName = sec.ID, sec.Name
							if crs, ok := courseByID[sec.CourseID]; ok && !crs.Deleted {
								g.CourseID, g.CourseName = crs.ID, crs.Name
							}
						}
					}
				} else {
					g.New = true
					g.ID = "new:" + g.Name
				}
				if g.CourseName != "" && g.SectionName != "" {
					g.Path = g.CourseName + " / " + g.SectionName + " / " + g.Name
				} else {
					g.Path = g.Name
				}
			}
		}
		c.CollectionID = g.ID
		status := "add"
		reason := ""
		var previous *Card
		key := importCardKey(c)
		matches := existing[key]
		if len(matches) == 1 {
			before := matches[0]
			previous = &before
		}
		allocCardSortOrder := func(groupID string) int {
			cur := nextCardSortOrder[groupID]
			if cur == 0 {
				cur = maxCardSortOrder[groupID]
			}
			cur++
			nextCardSortOrder[groupID] = cur
			return cur
		}
		if fileSeen[key] {
			status = "skip"
			reason = "文件内重复，采用第一条记录"
			p.Skipped++
		} else if len(matches) > 0 {
			fileSeen[key] = true
			if policy == "overwrite" {
				if len(matches) > 1 {
					issue(row.line, "目标卡片库中已有多张相同英文卡片，无法确定覆盖目标；请先整理，或选择保留已有卡片")
					continue
				}
				status, reason = "update", "覆盖卡片内容，保留原卡片ID和学习进度"
				c.ID, c.Emoji = matches[0].ID, matches[0].Emoji
				if cardSortOrder > 0 {
					c.SortOrder = cardSortOrder
				} else if matches[0].SortOrder > 0 {
					c.SortOrder = matches[0].SortOrder
				} else {
					c.SortOrder = allocCardSortOrder(g.ID)
				}
				p.Updated++
			} else {
				status, reason = "skip", "已有相同英文，保留原卡片和学习进度"
				if len(matches) > 1 {
					reason = "已有多张相同英文卡片，全部保留，不再次导入"
				}
				p.Skipped++
			}
		} else {
			if cardSortOrder > 0 {
				c.SortOrder = cardSortOrder
				if cardSortOrder > nextCardSortOrder[g.ID] {
					nextCardSortOrder[g.ID] = cardSortOrder
				}
			} else {
				c.SortOrder = allocCardSortOrder(g.ID)
			}
			p.Added++
			fileSeen[key] = true
		}
		if status != "skip" {
			if g.CourseNew && !courseUsed[g.CourseID] {
				courseUsed[g.CourseID] = true
				p.NewCourses++
			}
			if g.SectionNew && !sectionUsed[g.SectionID] {
				sectionUsed[g.SectionID] = true
				p.NewSections++
			}
			if !groupUsed[g.ID] {
				p.Groups = append(p.Groups, g)
				groupUsed[g.ID] = true
				if g.New {
					p.NewCollections++
				}
			}
		}
		p.Rows = append(p.Rows, importRow{
			Line:       row.line,
			Course:     g.CourseName,
			Section:    g.SectionName,
			UnitCode:   g.UnitCode,
			SortOrder:  g.SortOrder,
			Path:       g.Path,
			Collection: g.Name,
			Card:       c,
			Status:     status,
			Previous:   previous,
			Reason:     reason,
		})
	}
	if len(p.Rows) == 0 && len(p.Errors) == 0 {
		issue(0, "模板中没有填写卡片")
	}
	if err := p.fillIPA(ctx, dict); err != nil {
		return p, err
	}
	// Include the resolved destinations and duplicate decisions, so a changed preview must be reviewed again.
	encoded, _ := json.Marshal(struct {
		Owner string
		Plan  importPlan
	}{owner, p})
	hash := sha256.Sum256(encoded)
	p.Hash = hex.EncodeToString(hash[:])
	return p, nil
}

func (p *importPlan) fillIPA(ctx context.Context, dict *dictionary) error {
	keys := make([]string, 0)
	seen := map[string]bool{}
	pending := make(map[int]string)
	for i := range p.Rows {
		row := &p.Rows[i]
		if row.Status == "skip" || row.Card.Type != "word" || row.Card.IPA != "" {
			continue
		}
		if row.Previous != nil && strings.TrimSpace(row.Previous.IPA) != "" {
			row.Card.IPA = row.Previous.IPA
			row.IPASource = "existing"
			continue
		}
		key := normalizeAnswer(row.Card.Word)
		pending[i] = key
		if key != "" && !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	phonetics, err := dict.phonetics(ctx, keys)
	if err != nil {
		return err
	}
	for i, key := range pending {
		if ipa := phonetics[key]; ipa != "" {
			p.Rows[i].Card.IPA = ipa
			p.Rows[i].IPASource = "dictionary"
			p.IPAFilled++
		} else {
			p.IPAMissing++
		}
	}
	return nil
}

func (a *authService) importRoutes(mux *http.ServeMux, dict *dictionary) {
	mux.HandleFunc("GET /api/import/template", importTemplate)
	for _, action := range []string{"preview", "commit"} {
		action := action
		mux.HandleFunc("POST /api/import/"+action, func(w http.ResponseWriter, r *http.Request) {
			a.handleImport(w, r, dict, action, false)
		})
	}
}

func (a *authService) adminImportRoutes(mux *http.ServeMux, dict *dictionary) {
	mux.HandleFunc("GET /api/admin/import/template", importTemplate)
	for _, action := range []string{"preview", "commit"} {
		action := action
		mux.HandleFunc("POST /api/admin/import/"+action, func(w http.ResponseWriter, r *http.Request) {
			a.handleImport(w, r, dict, action, true)
		})
	}
}

func (a *authService) handleImport(w http.ResponseWriter, r *http.Request, dict *dictionary, action string, adminOnly bool) {
	var input importInput
	if readJSON(w, r, &input) != nil {
		http.Error(w, "文件或导入请求无效（文件不超过 2 MB）", 400)
		return
	}
	if input.DuplicatePolicy == "" {
		input.DuplicatePolicy = "keep"
	}
	if input.DuplicatePolicy != "keep" && input.DuplicatePolicy != "overwrite" {
		http.Error(w, "重复项处理方式无效", 400)
		return
	}
	var owner string
	if adminOnly {
		if currentAdmin(r) == nil {
			http.Error(w, "需要平台管理员权限", 403)
			return
		}
		if input.Target != "public" {
			http.Error(w, "平台管理后台仅支持导入公共库", 403)
			return
		}
		owner = "@public"
	} else {
		u := currentUser(r)
		if input.Target == "public" {
			http.Error(w, "公共库导入请使用平台管理后台", 403)
			return
		}
		if input.Target != "personal" {
			http.Error(w, "导入目标无效", 400)
			return
		}
		owner = u.ID
	}
	rows, err := readImportFile(input)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	scope := a.store.scope(owner)
	scope.writerMutex().Lock()
	defer scope.writerMutex().Unlock()
	tx, err := scope.Begin()
	if err != nil {
		http.Error(w, "无法读取导入目标", 500)
		return
	}
	defer tx.Rollback()
	digestInput := input
	digestInput.RequestID, digestInput.PreviewHash = "", ""
	encoded, _ := json.Marshal(digestInput)
	digest := sha256.Sum256(encoded)
	digestString := hex.EncodeToString(digest[:])
	if action == "commit" {
		if len(input.RequestID) < 8 || len(input.RequestID) > 100 || len(input.PreviewHash) != 64 {
			http.Error(w, "请先预览，再确认导入", 400)
			return
		}
		var previous, previousDigest string
		err := tx.QueryRow("SELECT digest,body FROM import_requests WHERE owner=? AND request_id=?", owner, input.RequestID).Scan(&previousDigest, &previous)
		if err == nil {
			if previousDigest != digestString {
				http.Error(w, "该导入请求已用于其他文件，请重新预览", 409)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Write([]byte(previous))
			return
		} else if !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "读取导入记录失败", 500)
			return
		}
	}
	p, err := buildImportPlan(r.Context(), tx, owner, input, rows, dict)
	if err != nil {
		http.Error(w, "读取卡片库或本地词典失败，请重试", 500)
		return
	}
	if action == "preview" {
		writeJSON(w, 200, p)
		return
	}
	if len(p.Errors) > 0 || p.Hash != input.PreviewHash {
		http.Error(w, "文件校验或目标数据已变化，请重新预览后导入", 409)
		return
	}
	result, err := commitImportPlanTx(tx, owner, p)
	if err != nil {
		http.Error(w, "导入失败，尚未保存本次更改", 500)
		return
	}
	body, _ := json.Marshal(result)
	if _, err := tx.Exec("INSERT INTO import_requests(owner,request_id,digest,body) VALUES(?,?,?,?)", owner, input.RequestID, digestString, string(body)); err != nil {
		http.Error(w, "保存导入记录失败", 500)
		return
	}
	if result.Added > 0 || result.Updated > 0 || result.NewCourses > 0 || result.NewSections > 0 || result.NewCollections > 0 {
		if actor, ok := auditActorFromRequest(r); ok {
			area := auditAreaForOwner(owner, actor)
			label := "个人库模板导入"
			if owner == "@public" {
				label = "公共库模板导入"
			}
			changed := make([]string, 0, 5)
			if result.NewCourses > 0 {
				changed = append(changed, "courses")
			}
			if result.NewSections > 0 {
				changed = append(changed, "courseSections")
			}
			if result.NewCollections > 0 {
				changed = append(changed, "collections")
			}
			if result.Added > 0 || result.Updated > 0 {
				changed = append(changed, "cards")
			}
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor,
				Area:          area,
				Module:        "imports",
				Action:        "import",
				TargetType:    "import",
				TargetID:      input.RequestID,
				TargetLabel:   label,
				Summary:       fmt.Sprintf("%s完成（新增卡片 %d、更新 %d、跳过 %d，新建卡片库 %d、教材 %d、册次 %d）", label, result.Added, result.Updated, result.Skipped, result.NewCollections, result.NewCourses, result.NewSections),
				ChangedFields: changed,
				Details: map[string]any{
					"format":          input.Format,
					"duplicatePolicy": input.DuplicatePolicy,
					"added":           result.Added,
					"updated":         result.Updated,
					"skipped":         result.Skipped,
					"newCourses":      result.NewCourses,
					"newSections":     result.NewSections,
					"newCollections":  result.NewCollections,
					"collectionCount": len(result.CollectionIDs),
					"collectionIds":   limitedIDList(result.CollectionIDs, 50),
				},
			}); err != nil {
				http.Error(w, "保存导入记录失败", 500)
				return
			}
		}
	}
	if tx.Commit() != nil {
		http.Error(w, "导入未完成，请重试同一请求", 500)
		return
	}
	writeJSON(w, 201, result)
}

func commitImportPlanTx(tx *sql.Tx, owner string, p importPlan) (importResult, error) {
	result := importResult{
		Added:          p.Added,
		Updated:        p.Updated,
		Skipped:        p.Skipped,
		NewCourses:     p.NewCourses,
		NewSections:    p.NewSections,
		NewCollections: p.NewCollections,
		CollectionIDs:  []string{},
	}
	insert := func(kind, id string, record any) error {
		body, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)", owner, kind, id, string(body)); err != nil {
			return err
		}
		// R13 v2 + 小尾巴二：导入新增的 courses/sections/collections/cards 同事务发变更。
		_, _, err = recordSyncChangeTx(context.Background(), tx, owner, kind, id, body, "")
		return err
	}
	courseIDs := map[string]string{}
	sectionIDs := map[string]string{}
	ids := map[string]string{}
	for _, group := range p.Groups {
		realCourseID := group.CourseID
		if group.CourseNew {
			if existingID, ok := courseIDs[group.CourseID]; ok {
				realCourseID = existingID
			} else {
				realCourseID = randomID()
				if err := insert("courses", realCourseID, Course{ID: realCourseID, Name: group.CourseName}); err != nil {
					return importResult{}, err
				}
				courseIDs[group.CourseID] = realCourseID
			}
		}
		realSectionID := group.SectionID
		if group.SectionNew {
			if existingID, ok := sectionIDs[group.SectionID]; ok {
				realSectionID = existingID
			} else {
				realSectionID = randomID()
				if err := insert("course_sections", realSectionID, CourseSection{ID: realSectionID, CourseID: realCourseID, Name: group.SectionName}); err != nil {
					return importResult{}, err
				}
				sectionIDs[group.SectionID] = realSectionID
			}
		}
		id := group.ID
		if group.New {
			id = randomID()
			col := Collection{
				ID:              id,
				Name:            group.Name,
				CourseSectionID: realSectionID,
				UnitCode:        group.UnitCode,
				SortOrder:       group.SortOrder,
			}
			if err := insert("collections", id, col); err != nil {
				return importResult{}, err
			}
		}
		ids[group.ID] = id
		result.CollectionIDs = append(result.CollectionIDs, id)
	}
	for _, row := range p.Rows {
		if row.Status == "skip" {
			continue
		}
		c := row.Card
		c.CollectionID = ids[c.CollectionID]
		if row.Status == "update" {
			body, _ := json.Marshal(c)
			res, err := tx.Exec("UPDATE user_records SET body=? WHERE owner=? AND kind='cards' AND id=?", string(body), owner, c.ID)
			if err != nil {
				return importResult{}, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				if _, _, err := recordSyncChangeTx(context.Background(), tx, owner, "cards", c.ID, body, ""); err != nil {
					return importResult{}, err
				}
			}
		} else {
			c.ID = randomID()
			if err := insert("cards", c.ID, c); err != nil {
				return importResult{}, err
			}
		}
	}
	return result, nil
}

func importTemplate(w http.ResponseWriter, r *http.Request) {
	writeCardSheet(w, r, "wordy-import-template", importExamples)
}
