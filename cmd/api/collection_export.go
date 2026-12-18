package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

func csvTextPrefix(value string) bool {
	first, _ := utf8.DecodeRuneInString(value)
	return value != "" && (strings.ContainsRune("=+-@'", first) || unicode.IsSpace(first) || unicode.IsControl(first) || first == '\ufeff')
}

func writeCardSheet(w http.ResponseWriter, r *http.Request, filename string, records [][]string) {
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "xlsx"
	}
	if format != "xlsx" && format != "csv" {
		http.Error(w, "导出格式仅支持 xlsx 或 csv", 400)
		return
	}
	var data []byte
	var err error
	if format == "csv" {
		var buffer bytes.Buffer
		buffer.WriteString("\ufeff")
		writer := csv.NewWriter(&buffer)
		writer.UseCRLF = true
		_ = writer.Write(importHeaders)
		for _, row := range records {
			escaped := append([]string(nil), row...)
			for i, value := range escaped {
				if csvTextPrefix(value) {
					escaped[i] = "'" + value
				}
			}
			if err = writer.Write(escaped); err != nil {
				break
			}
		}
		writer.Flush()
		if err == nil {
			err = writer.Error()
		}
		data = buffer.Bytes()
	} else {
		data, err = cardSpreadsheet(records)
	}
	if err != nil {
		http.Error(w, "生成文件失败，请检查卡片文本是否过长", 400)
		return
	}
	if len(data) > importFileLimit {
		http.Error(w, "导出文件超过2 MB，请拆分卡片库后导出", 400)
		return
	}
	contentType := "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	if format == "csv" {
		contentType = "text/csv; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename + "." + format}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Write(data)
}

func cardSpreadsheet(records [][]string) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetName("Sheet1", "卡片"); err != nil {
		return nil, err
	}
	for row, values := range append([][]string{importHeaders}, records...) {
		for col, value := range values {
			cell, _ := excelize.CoordinatesToCellName(col+1, row+1)
			if err := f.SetCellStr("卡片", cell, value); err != nil {
				return nil, err
			}
		}
	}
	_ = f.SetColWidth("卡片", "A", "A", 28)
	_ = f.SetColWidth("卡片", "B", "B", 10)
	_ = f.SetColWidth("卡片", "C", "H", 32)
	_ = f.SetColWidth("卡片", "I", "J", 24)
	_ = f.SetColWidth("卡片", "K", "L", 14)
	style, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Color: "FFFFFF"}, Fill: excelize.Fill{Type: "pattern", Color: []string{"7166E8"}, Pattern: 1}, Alignment: &excelize.Alignment{Vertical: "center"}})
	_ = f.SetCellStyle("卡片", "A1", "L1", style)
	_ = f.SetRowHeight("卡片", 1, 28)
	_ = f.SetPanes("卡片", &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
	_, _ = f.NewSheet("填写说明")
	instructions := []string{
		"Wordy 卡片库分享与导入", "在“卡片”工作表填写，保留第一行表头。下载空模板时请替换或删除示例行。导出的卡片库可直接导入。",
		"必填：类型、英文、中文。类型填写 单词 / 句子，也支持 word / sentence。",
		"卡片库：作为单元名称，按该列分组创建或追加到同名卡片库；也可在导入面板选择已有卡片库，覆盖该列。",
		"可选教材列：教材名称、册次名称、单元编号、单元排序。填写教材名称与册次名称时，将在同一教材与册次下匹配或创建单元，上下册同名单元不会合并。",
		"选填：音标、例句、例句中文、其他答案。其他答案在同一单元格内换行分隔。",
		fmt.Sprintf("每次不超过 %d 张、文件不超过 2 MB。使用纯文本，不支持单元格公式。", importLimit),
		"同一卡片库内按类型和英文识别重复（忽略大小写、多余空格和句尾标点），即使中文不同也默认保留已有卡片。",
		"可显式选择覆盖已有内容，沿用原卡片ID并保留学习进度；覆盖会替换中文、音标、例句与参考答案，空白选填字段也会清空。",
		"同一文件内重复的英文采用第一条记录；有多张同英文旧卡片时，不自动选择覆盖目标。",
		"分享文件不包含账号、学习进度、媒体权限或录音。导入后可在语音库生成并下载录音。",
	}
	for i, text := range instructions {
		_ = f.SetCellStr("填写说明", fmt.Sprintf("A%d", i+1), text)
		_ = f.SetRowHeight("填写说明", i+1, 36)
	}
	_ = f.SetColWidth("填写说明", "A", "A", 100)
	noteStyle, _ := f.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{WrapText: true, Vertical: "center"}})
	_ = f.SetCellStyle("填写说明", "A1", fmt.Sprintf("A%d", len(instructions)), noteStyle)
	buffer, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func (a *authService) collectionExportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/collections/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		a.exportCollection(w, r, currentUser(r).ID)
	})
}

func (a *authService) adminCollectionExportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/public/collections/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		if currentAdmin(r) == nil {
			http.Error(w, "需要平台管理员权限", 403)
			return
		}
		a.exportCollection(w, r, "@public")
	})
}

func (a *authService) exportCollection(w http.ResponseWriter, r *http.Request, owner string) {
	tx, err := a.store.Begin()
	if err != nil {
		http.Error(w, "读取卡片库失败", 500)
		return
	}
	defer tx.Rollback()
	var group Collection
	if readRecord(tx, owner, "collections", r.PathValue("id"), &group) != nil || group.Deleted || group.Archived {
		http.Error(w, "卡片库不存在或不可用", 404)
		return
	}
	var courseName, sectionName string
	if group.CourseSectionID != "" {
		var sec CourseSection
		if readRecord(tx, owner, "course_sections", group.CourseSectionID, &sec) == nil && !sec.Deleted {
			sectionName = sec.Name
			var crs Course
			if readRecord(tx, owner, "courses", sec.CourseID, &crs) == nil && !crs.Deleted {
				courseName = crs.Name
			}
		}
	}
	sortOrderText := ""
	if group.SortOrder > 0 || group.CourseSectionID != "" {
		sortOrderText = strconv.Itoa(group.SortOrder)
	}
	rows, err := tx.Query("SELECT body FROM user_records WHERE owner=? AND kind='cards' AND json_extract(body,'$.collectionId')=? ORDER BY id", owner, group.ID)
	if err != nil {
		http.Error(w, "读取卡片失败", 500)
		return
	}
	records := [][]string{}
	for rows.Next() {
		var body string
		var c Card
		if err = rows.Scan(&body); err != nil {
			break
		}
		if err = json.Unmarshal([]byte(body), &c); err != nil {
			break
		}
		if c.Deleted {
			continue
		}
		kind := "单词"
		if c.Type == "sentence" {
			kind = "句子"
		}
		records = append(records, []string{
			group.Name, kind, c.Word, c.Meaning, c.IPA, c.Example, c.Translation, strings.Join(c.Answers, "\n"),
			courseName, sectionName, group.UnitCode, sortOrderText,
		})
		if len(records) > importLimit {
			break
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	tx.Rollback()
	if err != nil {
		http.Error(w, "读取卡片失败", 500)
		return
	}
	if len(records) == 0 {
		http.Error(w, "此卡片库暂无卡片，添加后再导出", 400)
		return
	}
	if len(records) > importLimit {
		http.Error(w, fmt.Sprintf("此卡片库超过 %d 张，请拆分卡片库后导出", importLimit), 400)
		return
	}
	writeCardSheet(w, r, group.Name, records)
}
