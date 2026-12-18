package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFiveThousandCardImportAndExport(t *testing.T) {
	_, author, reader := accountServer(t)
	registerAccount(t, author, "large-author")
	registerAccount(t, reader, "large-reader")

	const cardCount = 5000
	rows := make([][]string, 0, cardCount+1)
	for i := 1; i <= cardCount+1; i++ {
		rows = append(rows, []string{"批量词汇", "单词", fmt.Sprintf("word %04d", i), "单词释义", "/wɜːd/", "This is a word.", "这是一个单词。", ""})
	}
	input := csvImport(rows[:cardCount]...)
	started := time.Now()
	plan := previewImport(t, author, input)
	t.Logf("5,000-row CSV preview: %s", time.Since(started))
	if len(plan.Errors) != 0 || plan.Added != cardCount {
		t.Fatalf("preview added %d cards, errors: %v", plan.Added, plan.Errors)
	}
	started = time.Now()
	result := commitImport(t, author, input, plan, "large-vocabulary-import")
	t.Logf("5,000-row CSV commit: %s", time.Since(started))
	if result.Added != cardCount || len(result.CollectionIDs) != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}

	path := "/api/collections/" + result.CollectionIDs[0] + "/export"
	for _, format := range []string{"csv", "xlsx"} {
		status, data, _ := author.request("GET", path+"?format="+format, nil)
		if status != 200 {
			t.Fatalf("export %s: %d %s", format, status, data)
		}
		started = time.Now()
		reimport := previewImport(t, reader, importInput{Format: format, Target: "personal", Data: data})
		t.Logf("5,000-row %s (%d bytes) reimport preview: %s", format, len(data), time.Since(started))
		if len(reimport.Errors) != 0 || reimport.Added != cardCount {
			t.Fatalf("%s preview added %d cards, errors: %v", format, reimport.Added, reimport.Errors)
		}
	}
	for _, format := range []string{"csv", "xlsx"} {
		overLimit := csvImport(rows...)
		if format == "xlsx" {
			data, err := cardSpreadsheet(rows)
			if err != nil {
				t.Fatal(err)
			}
			overLimit.Format, overLimit.Data = format, data
		}
		status, body, _ := reader.request("POST", "/api/import/preview", overLimit)
		if status != 400 || !strings.Contains(string(body), "最多导入 5000 张卡片") {
			t.Fatalf("%s accepted a 5,001-row file: %d %s", format, status, body)
		}
	}
	extra := csvImport(rows[cardCount])
	commitImport(t, author, extra, previewImport(t, author, extra), "large-vocabulary-extra")
	if status, body, _ := author.request("GET", path, nil); status != 400 || !strings.Contains(string(body), "超过 5000 张") {
		t.Fatalf("unexpected oversized export response: %d %s", status, body)
	}
}

func TestCollectionShareRoundTripAndDuplicatePolicies(t *testing.T) {
	s, a, b := accountServer(t)
	ua := registerAccount(t, a, "author")
	registerAccount(t, b, "reader")
	group := Collection{ID: "share-book", Name: "绘本《花园》"}
	a.request("POST", "/api/collections", group)
	word := seedCards[0]
	word.ID, word.CollectionID = "share-apple", group.ID
	word.Example, word.Translation = `He said, "Hello!"`, "他说：“你好！”"
	word.Answers = []string{"an apple", "the apple"}
	sentence := seedCards[5]
	sentence.ID, sentence.CollectionID = "share-sentence", group.ID
	a.request("POST", "/api/cards", word)
	a.request("POST", "/api/cards", sentence)
	deleted := word
	deleted.ID, deleted.Word, deleted.Deleted = "not-exported", "deleted", true
	a.request("POST", "/api/cards", deleted)
	attempt := Attempt{ID: "author-progress", CardID: word.ID, Mode: "translate", Answer: "apple", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if status, body, _ := a.request("POST", "/api/attempts", attempt); status != 200 {
		t.Fatal(string(body))
	}
	for _, format := range []string{"xlsx", "csv"} {
		status, file, headers := a.request("GET", "/api/collections/"+group.ID+"/export?format="+format, nil)
		if status != 200 {
			t.Fatalf("export %s: %d %s", format, status, file)
		}
		_, parameters, err := mime.ParseMediaType(headers.Get("Content-Disposition"))
		if err != nil || parameters["filename"] != group.Name+"."+format {
			t.Fatal("filename did not survive Unicode", headers)
		}
		input := importInput{Format: format, Data: file, Target: "personal"}
		rows, err := readImportFile(input)
		if err != nil || len(rows) != 3 {
			t.Fatal("export not compatible with template import", err, len(rows))
		}
		plan := previewImport(t, b, input)
		if format == "xlsx" {
			if plan.Added != 2 || plan.NewCollections != 1 {
				t.Fatal("sharing preview", plan)
			}
			commitImport(t, b, input, plan, "share-xlsx-to-reader")
			_, body, _ := b.request("GET", "/api/cards", nil)
			var copied []Card
			json.Unmarshal(body, &copied)
			if len(copied) != 2 {
				t.Fatal("deleted or missing cards in share", copied)
			}
			for _, card := range copied {
				if card.ID == word.ID || card.ID == sentence.ID {
					t.Fatal("share reused another user's card ID")
				}
				if card.Word == word.Word && (!reflect.DeepEqual(card.Answers, word.Answers) || card.Example != word.Example || card.IPA != word.IPA || card.Translation != word.Translation) {
					t.Fatal("share lost fields", card)
				}
			}
			_, body, _ = b.request("GET", "/api/attempts", nil)
			if strings.TrimSpace(string(body)) != "[]" {
				t.Fatal("share exported learning progress")
			}
		} else if plan.Added != 0 || plan.Skipped != 2 {
			t.Fatal("CSV after XLSX duplicated cards", plan)
		}
		// Existing personal changes must survive the default import even when meaning differs.
		changed := word
		changed.Meaning, changed.IPA = "用户自己整理的苹果释义", "/custom/"
		a.request("POST", "/api/cards", changed)
		keep := previewImport(t, a, input)
		if keep.Added != 0 || keep.Updated != 0 || keep.Skipped != 2 {
			t.Fatal("different meaning bypassed dedup", keep)
		}
		commitImport(t, a, input, keep, "keep-original-"+format)
		var saved Card
		s.scope(ua.ID).get("cards", word.ID, &saved)
		if saved.Meaning != changed.Meaning || saved.IPA != changed.IPA {
			t.Fatal("default import overwrote personal edits")
		}
		input.DuplicatePolicy = "overwrite"
		update := previewImport(t, a, input)
		if update.Updated != 2 || update.Added != 0 {
			t.Fatal("overwrite did not resolve existing records", update)
		}
		input.PreviewHash, input.RequestID = keep.Hash, "wrong-policy-"+format
		if status, _, _ := a.request("POST", "/api/import/commit", input); status != 409 {
			t.Fatal("policy changed without preview")
		}
		result := commitImport(t, a, input, update, "overwrite-original-"+format)
		if result.Updated != 2 || result.Added != 0 {
			t.Fatal("overwrite created new cards", result)
		}
		s.scope(ua.ID).get("cards", word.ID, &saved)
		if saved.Meaning != word.Meaning || saved.IPA != word.IPA || saved.Emoji != word.Emoji {
			t.Fatal("overwrite did not preserve ID/emoji or replace fields", saved)
		}
		var progress Attempt
		if s.scope(ua.ID).get("attempts", attempt.ID, &progress) != nil || progress.CardID != word.ID || progress.Result != "correct" {
			t.Fatal("overwrite erased or detached progress")
		}
	}
	if status, _, _ := b.request("GET", "/api/collections/share-book/export", nil); status != 404 {
		t.Fatal("foreign export allowed")
	}
	if status, _, _ := b.request("GET", "/api/admin/public/collections/system-starter/export", nil); status != 403 {
		t.Fatal("reader can export admin draft data")
	}
	if status, _, _ := a.request("GET", "/api/admin/public/collections/system-starter/export", nil); status != 403 {
		t.Fatal("first registered user must not export admin public data")
	}
	loginPlatformAdmin(t, s, a, "export_platform_admin")
	if status, _, _ := a.request("GET", "/api/admin/public/collections/system-starter/export", nil); status != 200 {
		t.Fatal("admin public export failed")
	}
	response, err := http.Get(a.base + "/api/collections/share-book/export")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("anonymous export allowed")
	}
}

func TestDuplicateImportFileFirstAndAmbiguousExistingCards(t *testing.T) {
	s, a, _ := accountServer(t)
	u := registerAccount(t, a, "author")
	group := Collection{ID: "dedup-book", Name: "词汇"}
	a.request("POST", "/api/collections", group)
	card := seedCards[0]
	card.ID, card.CollectionID = "first-apple", group.ID
	a.request("POST", "/api/cards", card)
	input := csvImport([]string{"词汇", "单词", " APPLE! ", "新释义", "", "", "", ""}, []string{"词汇", "单词", "apple", "文件第二份释义", "", "", "", ""})
	input.DuplicatePolicy = "overwrite"
	plan := previewImport(t, a, input)
	if plan.Updated != 1 || plan.Skipped != 1 || plan.Rows[1].Reason != "文件内重复，采用第一条记录" {
		t.Fatal("duplicate file rows overwrite each other", plan)
	}
	commitImport(t, a, input, plan, "overwrite-first-only")
	var saved Card
	s.scope(u.ID).get("cards", card.ID, &saved)
	if saved.Meaning != "新释义" {
		t.Fatal("last duplicate won")
	}
	card.ID, card.Meaning = "second-apple", "历史中另一个释义"
	a.request("POST", "/api/cards", card)
	plan = previewImport(t, a, input)
	if len(plan.Errors) == 0 {
		t.Fatal("ambiguous overwrite accepted")
	}
	input.DuplicatePolicy = "keep"
	plan = previewImport(t, a, input)
	if len(plan.Errors) != 0 || plan.Skipped != 2 || plan.Added != 0 {
		t.Fatal("default keep did not preserve ambiguous originals", plan)
	}
}

func TestShareCSVTextEscaping(t *testing.T) {
	record := []string{"+词汇", "单词", "=SUM(1,2)", "@词义", "+ipa", "-example", "'quoted", "\tanswer"}
	w := httptest.NewRecorder()
	writeCardSheet(w, httptest.NewRequest("GET", "/?format=csv", nil), "share", [][]string{record})
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("'=SUM")) {
		t.Fatal("CSV formula prefix was not escaped")
	}
	rows, err := readImportFile(importInput{Format: "csv", Data: w.Body.Bytes()})
	if err != nil || !reflect.DeepEqual(rows[1].values, record) {
		t.Fatal("CSV text escaping changed imported content", rows, err)
	}
}

func TestExportIncludesCourseMetadataForPersonalAndPublic(t *testing.T) {
	s, user, reader := accountServer(t)
	registerAccount(t, user, "export_meta_user")
	registerAccount(t, reader, "export_meta_reader")

	// 1. 个人卡片库挂载到教材和册次
	if status, body, _ := user.request("POST", "/api/courses", Course{ID: "p-course", Name: "人教 PEP"}); status != 200 {
		t.Fatalf("create personal course: %d %s", status, body)
	}
	if status, body, _ := user.request("POST", "/api/course-sections", CourseSection{ID: "p-sec", CourseID: "p-course", Name: "三年级上册", SortOrder: 1}); status != 200 {
		t.Fatalf("create personal section: %d %s", status, body)
	}
	if status, body, _ := user.request("POST", "/api/collections", Collection{
		ID: "p-col", Name: "Unit 1", CourseSectionID: "p-sec", UnitCode: "U1", SortOrder: 2,
	}); status != 200 {
		t.Fatalf("create personal collection: %d %s", status, body)
	}
	c := seedCards[0]
	c.ID, c.CollectionID = "p-card-1", "p-col"
	if status, body, _ := user.request("POST", "/api/cards", c); status != 200 && status != 201 {
		t.Fatalf("create personal card: %d %s", status, body)
	}

	// 验证个人导出 CSV 与 XLSX 均包含教材名称、册次名称、单元编号和排序
	for _, format := range []string{"csv", "xlsx"} {
		status, file, _ := user.request("GET", "/api/collections/p-col/export?format="+format, nil)
		if status != 200 {
			t.Fatalf("personal export %s: %d %s", format, status, file)
		}
		rows, err := readImportFile(importInput{Format: format, Data: file})
		if err != nil || len(rows) != 2 {
			t.Fatalf("read exported %s: err=%v rows=%d", format, err, len(rows))
		}
		if len(rows[1].values) < 12 || rows[1].values[8] != "人教 PEP" || rows[1].values[9] != "三年级上册" || rows[1].values[10] != "U1" || rows[1].values[11] != "2" {
			t.Fatalf("personal %s export missing course metadata: %+v", format, rows[1].values)
		}
		// 另一用户直接预览导入，应还原完整路径
		plan := previewImport(t, reader, importInput{Format: format, Target: "personal", Data: file})
		if len(plan.Errors) != 0 || plan.Rows[0].Path != "人教 PEP / 三年级上册 / Unit 1" || plan.Groups[0].UnitCode != "U1" || plan.Groups[0].SortOrder != 2 {
			t.Fatalf("reimport preview of personal %s failed: %+v", format, plan)
		}
	}

	// 2. 平台公共卡片库导出同样带出教材名称、册次名称、单元编号和排序
	jar, _ := cookiejar.New(nil)
	admin := accountClient{client: &http.Client{Jar: jar}, base: user.base, t: t, auth: user.auth, mail: user.mail}
	loginPlatformAdmin(t, s, admin, "export_admin")

	if status, body, _ := admin.request("POST", "/api/admin/public/courses", Course{ID: "pub-c", Name: "外研社"}); status != 200 {
		t.Fatalf("create pub course: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{ID: "pub-s", CourseID: "pub-c", Name: "四年级下册", SortOrder: 1}); status != 200 {
		t.Fatalf("create pub section: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", Collection{
		ID: "pub-u", Name: "Module 1", CourseSectionID: "pub-s", UnitCode: "M1", SortOrder: 3, Published: true,
	}); status != 200 {
		t.Fatalf("create pub collection: %d %s", status, body)
	}
	pc := seedCards[1]
	pc.ID, pc.CollectionID = "pub-card-1", "pub-u"
	if status, body, _ := admin.request("POST", "/api/admin/public/cards", pc); status != 200 && status != 201 {
		t.Fatalf("create pub card: %d %s", status, body)
	}

	status, pubFile, _ := admin.request("GET", "/api/admin/public/collections/pub-u/export?format=csv", nil)
	if status != 200 {
		t.Fatalf("public export csv: %d %s", status, pubFile)
	}
	pubRows, err := readImportFile(importInput{Format: "csv", Data: pubFile})
	if err != nil || len(pubRows) != 2 {
		t.Fatalf("read public export csv: err=%v rows=%d", err, len(pubRows))
	}
	if len(pubRows[1].values) < 12 || pubRows[1].values[8] != "外研社" || pubRows[1].values[9] != "四年级下册" || pubRows[1].values[10] != "M1" || pubRows[1].values[11] != "3" {
		t.Fatalf("public export missing course metadata: %+v", pubRows[1].values)
	}
}
