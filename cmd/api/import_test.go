package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func csvImport(rows ...[]string) importInput {
	var buffer bytes.Buffer
	w := csv.NewWriter(&buffer)
	_ = w.Write(importHeaders)
	_ = w.WriteAll(rows)
	return importInput{Format: "csv", Data: buffer.Bytes(), Target: "personal"}
}
func previewImport(t *testing.T, c accountClient, input importInput) importPlan {
	t.Helper()
	path := "/api/import/preview"
	if input.Target == "public" {
		path = "/api/admin/import/preview"
	}
	status, body, _ := c.request("POST", path, input)
	if status != 200 {
		t.Fatalf("preview %d %s", status, body)
	}
	var p importPlan
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	return p
}
func commitImport(t *testing.T, c accountClient, input importInput, plan importPlan, request string) importResult {
	t.Helper()
	input.PreviewHash, input.RequestID = plan.Hash, request
	path := "/api/import/commit"
	if input.Target == "public" {
		path = "/api/admin/import/commit"
	}
	status, body, _ := c.request("POST", path, input)
	if status != 201 && status != 200 {
		t.Fatalf("commit %d %s", status, body)
	}
	var result importResult
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestTemplateImportFillsIPAInPreviewAndSavedCards(t *testing.T) {
	dir := t.TempDir()
	data := "word,phonetic,definition,translation\napple, [ˈæpl] ,fruit,苹果\npear,peə,fruit,梨\nice cream,/aɪs kriːm/,dessert,冰淇淋\n"
	if err := os.WriteFile(filepath.Join(dir, "ecdict.csv"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	dict, err := openDictionary(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dict.Close() })
	s, admin, reader := accountServerWithDictionary(t, dict)
	loginPlatformAdmin(t, s, admin, "ipa_platform_admin")
	user := registerAccount(t, reader, "reader")
	input := csvImport(
		[]string{"词汇", "单词", "APPLE!", "苹果", "", "", "", ""},
		[]string{"词汇", "单词", "pear", "梨", "/custom/", "", "", ""},
		[]string{"词汇", "单词", "apple pear", "苹果梨", "", "", "", ""},
		[]string{"词汇", "单词", "ice  cream", "冰淇淋", "", "", "", ""},
		[]string{"词汇", "句子", "Apple.", "苹果。", "", "", "", ""},
		[]string{"词汇", "单词", "apple", "重复", "", "", "", ""},
	)
	p := previewImport(t, reader, input)
	if len(p.Rows) != 6 || p.IPAFilled != 2 || p.IPAMissing != 1 || !p.DictionaryAvailable || p.Rows[0].IPASource != "dictionary" {
		t.Fatalf("unexpected IPA preview: %+v", p)
	}
	if p.Rows[0].Card.IPA != "/ˈæpl/" || p.Rows[1].Card.IPA != "/custom/" || p.Rows[2].Card.IPA != "" ||
		p.Rows[3].Card.IPA != "/aɪs kriːm/" || p.Rows[4].Card.IPA != "" || p.Rows[5].Status != "skip" || p.Rows[5].Card.IPA != "" {
		t.Fatalf("incorrect IPA values: %+v", p.Rows)
	}
	result := commitImport(t, reader, input, p, "ipa-personal")
	if result.Added != 5 || result.Skipped != 1 {
		t.Fatalf("unexpected import result: %+v", result)
	}
	var apple Card
	if err := readRecordByWordForImportTest(s.scope(user.ID), "APPLE!", &apple); err != nil || apple.IPA != p.Rows[0].Card.IPA {
		t.Fatalf("preview IPA did not persist: %+v, %v", apple, err)
	}

	overwrite := importInput{Format: "csv", Target: "personal", DuplicatePolicy: "overwrite", CollectionID: result.CollectionIDs[0],
		Data: []byte("类型,英文,中文\n单词,pear,香梨\n")}
	p = previewImport(t, reader, overwrite)
	if len(p.Rows) != 1 || p.Rows[0].IPASource != "existing" || p.Rows[0].Card.IPA != "/custom/" {
		t.Fatalf("blank import should keep the existing IPA: %+v", p)
	}
	commitImport(t, reader, overwrite, p, "ipa-overwrite")

	w := httptest.NewRecorder()
	writeCardSheet(w, httptest.NewRequest("GET", "/", nil), "public-ipa", [][]string{
		{"公共词汇", "单词", "pear", "梨", "", "", "", ""},
	})
	public := importInput{Format: "xlsx", Target: "public", Data: w.Body.Bytes()}
	p = previewImport(t, admin, public)
	if len(p.Rows) != 1 || p.Rows[0].Card.IPA != "/peə/" || p.IPAFilled != 1 {
		t.Fatalf("public Excel preview did not fill IPA: %+v", p)
	}
	if _, err := dict.Exec("UPDATE entries SET ipa = 'pɛə' WHERE word = 'pear'"); err != nil {
		t.Fatal(err)
	}
	public.PreviewHash, public.RequestID = p.Hash, "ipa-public"
	if status, _, _ := admin.request("POST", "/api/admin/import/commit", public); status != 409 {
		t.Fatalf("stale IPA preview accepted: %d", status)
	}
	p = previewImport(t, admin, public)
	commitImport(t, admin, public, p, "ipa-public")
	var pear Card
	if err := readRecordByWordForImportTest(s.scope("@public"), "pear", &pear); err != nil || pear.IPA != "/pɛə/" {
		t.Fatalf("new public IPA did not persist: %+v, %v", pear, err)
	}
}

func readRecordByWordForImportTest(s *store, word string, card *Card) error {
	var body string
	err := s.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind='cards' AND json_extract(body,'$.word')=?", s.owner, word).Scan(&body)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), card)
}

func TestTemplateImportPermissionsIsolationAndRetry(t *testing.T) {
	s, admin, reader := accountServer(t)
	loginPlatformAdmin(t, s, admin, "import_platform_admin")
	user := registerAccount(t, reader, "reader")
	input := csvImport(
		[]string{"一年级", "单词", "pear", "梨", "/peə/", "I eat a pear.", "我吃一个梨。", ""},
		[]string{"一年级", "单词", " PEAR ", "梨", "", "", "", ""},
		[]string{"绘本", "句子", "Hello, my friend!", "你好，我的朋友！", "", "", "", "Hi, my friend!\nHello, friend!"},
	)
	plan := previewImport(t, reader, input)
	if len(plan.Errors) != 0 || plan.Added != 2 || plan.Skipped != 1 || plan.NewCollections != 2 || len(plan.Rows[2].Card.Answers) != 2 {
		t.Fatalf("unexpected preview: %+v", plan)
	}
	var count int
	s.QueryRow("SELECT count(*) FROM user_records WHERE owner=?", user.ID).Scan(&count)
	if count != 0 {
		t.Fatal("preview wrote records")
	}
	result := commitImport(t, reader, input, plan, "import-request-1")
	retry := commitImport(t, reader, input, plan, "import-request-1")
	if result.Added != 2 || fmt.Sprint(result) != fmt.Sprint(retry) {
		t.Fatal("request retry not idempotent")
	}
	if status, _, _ := admin.request("GET", "/api/cards", nil); status != 401 {
		t.Fatalf("platform admin session must not read personal cards: %d", status)
	}
	plan = previewImport(t, reader, input)
	if plan.Added != 0 || plan.Skipped != 3 || plan.NewCollections != 0 {
		t.Fatal("reimport duplicated records", plan)
	}
	publicInput := input
	publicInput.Target = "public"
	if status, _, _ := reader.request("POST", "/api/import/preview", publicInput); status != 403 {
		t.Fatal("reader can import public cards")
	}
	publicInput.RequestID, publicInput.PreviewHash = "forged-request", strings.Repeat("a", 64)
	if status, _, _ := reader.request("POST", "/api/import/commit", publicInput); status != 403 {
		t.Fatal("reader can commit public cards")
	}
	plan = previewImport(t, admin, publicInput)
	result = commitImport(t, admin, publicInput, plan, "public-import-1")
	_, body, _ := reader.request("GET", "/api/public/collections/"+result.CollectionIDs[0], nil)
	if bytes.Contains(body, []byte("pear")) {
		t.Fatal("new public draft exposed")
	}
	var group Collection
	s.scope("@public").get("collections", result.CollectionIDs[0], &group)
	if group.Published || group.Name != "一年级" {
		t.Fatal("public import did not create draft")
	}
	// An existing published collection retains its publication state.
	group.Published = true
	s.scope("@public").put("collections", group.ID, group)
	publicInput = csvImport([]string{"ignored", "单词", "plum", "李子", "", "", "", ""})
	publicInput.Target, publicInput.CollectionID = "public", group.ID
	plan = previewImport(t, admin, publicInput)
	if plan.DictionaryAvailable || plan.IPAMissing != 1 || plan.IPAFilled != 0 {
		t.Fatal("unavailable dictionary should allow importing an empty IPA", plan)
	}
	commitImport(t, admin, publicInput, plan, "public-append-2")
	_, body, _ = reader.request("GET", "/api/public/collections/"+group.ID, nil)
	if !bytes.Contains(body, []byte("plum")) {
		t.Fatal("append not visible in published group")
	}
	publicInput.Target = "personal"
	plan = previewImport(t, reader, publicInput)
	if len(plan.Errors) == 0 {
		t.Fatal("public or foreign destination accepted as personal")
	}
}

func TestImportValidationStalePreviewAndAtomicRollback(t *testing.T) {
	s, client, _ := accountServer(t)
	u := registerAccount(t, client, "parent")
	valid := []string{"课本", "单词", "tree", "树", "", "", "", ""}
	input := csvImport(valid, []string{"课本", "单词", "", "缺少英文", "", "", "", ""})
	plan := previewImport(t, client, input)
	if len(plan.Errors) != 1 || plan.Errors[0].Line != 3 {
		t.Fatal("missing row error", plan)
	}
	input.PreviewHash, input.RequestID = plan.Hash, "invalid-request"
	if status, _, _ := client.request("POST", "/api/import/commit", input); status != 409 {
		t.Fatal("invalid rows committed")
	}
	var count int
	s.QueryRow("SELECT count(*) FROM user_records WHERE owner=?", u.ID).Scan(&count)
	if count != 0 {
		t.Fatal("validation wrote partial data")
	}
	input = csvImport(valid)
	plan = previewImport(t, client, input)
	commitImport(t, client, input, plan, "first-request")
	input.PreviewHash, input.RequestID = plan.Hash, "stale-request"
	if status, _, _ := client.request("POST", "/api/import/commit", input); status != 409 {
		t.Fatal("stale preview accepted")
	}
	// Failure after inserting the first card must roll back the entire new group.
	input = csvImport([]string{"回滚测试", "单词", "goodword", "好词", "", "", "", ""}, []string{"回滚测试", "单词", "badword", "坏词", "", "", "", ""})
	plan = previewImport(t, client, input)
	_, err := s.Exec(`CREATE TRIGGER fail_import BEFORE INSERT ON user_records WHEN NEW.kind='cards' AND json_extract(NEW.body,'$.word')='badword' BEGIN SELECT RAISE(ABORT,'test failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	input.PreviewHash, input.RequestID = plan.Hash, "rollback-request"
	if status, _, _ := client.request("POST", "/api/import/commit", input); status != 500 {
		t.Fatal("expected write failure")
	}
	s.QueryRow("SELECT count(*) FROM user_records WHERE owner=? AND (json_extract(body,'$.name')='回滚测试' OR json_extract(body,'$.word')='goodword')", u.ID).Scan(&count)
	if count != 0 {
		t.Fatal("partial import survived rollback")
	}
}

func TestImportFormatsTemplateAndLimits(t *testing.T) {
	request := httptest.NewRequest("GET", "/api/import/template", nil)
	w := httptest.NewRecorder()
	importTemplate(w, request)
	rows, err := readImportFile(importInput{Format: "xlsx", Data: w.Body.Bytes()})
	if err != nil || len(rows) != 3 || rows[2].values[2] != "I like reading books." {
		t.Fatal("Excel template round trip failed", err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	_ = book.SetCellFormula("卡片", "C2", `"apple"`)
	formulaFile, _ := book.WriteToBuffer()
	if _, err := readImportFile(importInput{Format: "xlsx", Data: formulaFile.Bytes()}); err == nil {
		t.Fatal("formula accepted")
	}
	w = httptest.NewRecorder()
	importTemplate(w, httptest.NewRequest("GET", "/api/import/template?format=csv", nil))
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("\xef\xbb\xbf")) {
		t.Fatal("CSV template missing UTF-8 BOM")
	}
	if rows, err := readImportFile(importInput{Format: "csv", Data: w.Body.Bytes()}); err != nil || len(rows) != 3 {
		t.Fatal("CSV template round trip failed", err)
	}
	quoted := csvImport([]string{"绘本", "句子", `He said, "Hello!"`, "他说：“你好！”", "", "", "", "Hi!\nHello!"})
	if rows, err := readImportFile(quoted); err != nil || rows[1].values[2] != `He said, "Hello!"` || rows[1].values[7] != "Hi!\nHello!" {
		t.Fatal("quoted CSV or multiline cell corrupted", err)
	}
	for _, input := range []importInput{
		{Format: "xlsx", Data: []byte("broken")},
		{Format: "csv", Data: []byte{0xff, 0xfe}},
		{Format: "xls", Data: []byte("unsupported")},
		{Format: "csv", Data: []byte(strings.Repeat("x", importFileLimit+1))},
		{Format: "csv", Data: []byte("英文,中文\na,b\n" + strings.Repeat("c,d\n", importLimit))},
	} {
		if _, err := readImportFile(input); err == nil {
			t.Fatal("invalid file accepted", input.Format)
		}
	}
}

func TestImportHeaderAndDestinationValidation(t *testing.T) {
	s, _ := testStore(t)
	owner := "test-owner"
	scope := s.scope(owner)
	for _, group := range []Collection{{ID: "same-1", Name: "同名"}, {ID: "same-2", Name: "同名"}, {ID: "archived", Name: "归档", Archived: true}} {
		if err := scope.put("collections", group.ID, group); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		input importInput
		want  string
	}{
		{importInput{Format: "csv", Data: []byte("类型,英文,含义\n单词,cat,猫"), Target: "personal"}, "缺少必填列"},
		{importInput{Format: "csv", Data: []byte("类型,英文,中文,英文\n单词,cat,猫,cat"), Target: "personal"}, "表头重复"},
		{csvImport([]string{"同名", "单词", "cat", "猫", "", "", "", ""}), "多个同名"},
		{csvImport([]string{"", "单词", "cat", "猫", "", "", "", ""}), "卡片库名称"},
	}
	for _, test := range cases {
		rows, err := readImportFile(test.input)
		if err != nil {
			t.Fatal(err)
		}
		tx, _ := s.Begin()
		plan, err := buildImportPlan(t.Context(), tx, owner, test.input, rows, nil)
		tx.Rollback()
		body, _ := json.Marshal(plan.Errors)
		if err != nil || !bytes.Contains(body, []byte(test.want)) {
			t.Fatal("unexpected error", string(body), err)
		}
	}
	input := csvImport([]string{"ignored", "单词", "cat", "猫", "", "", "", ""})
	for _, destination := range []string{"archived", "foreign-id"} {
		input.CollectionID = destination
		rows, _ := readImportFile(input)
		tx, _ := s.Begin()
		plan, err := buildImportPlan(t.Context(), tx, owner, input, rows, nil)
		tx.Rollback()
		if err != nil || len(plan.Errors) == 0 {
			t.Fatal("invalid destination accepted", destination)
		}
	}
	input.CollectionID = "same-1"
	rows, _ := readImportFile(input)
	tx, _ := s.Begin()
	plan, err := buildImportPlan(t.Context(), tx, owner, input, rows, nil)
	tx.Rollback()
	if err != nil || len(plan.Errors) != 0 || plan.Rows[0].Card.CollectionID != "same-1" {
		t.Fatal("explicit destination did not resolve ambiguity", plan, err)
	}
}

func TestImportCourseTemplateCompatibilityAndPathMatching(t *testing.T) {
	_, user, _ := accountServer(t)
	registerAccount(t, user, "course_import_user")

	// 1. 旧模板（仅含前 8 列，不含教材列）完全向下兼容
	legacyCSV := "卡片库,类型,英文,中文,音标,例句,例句中文,其他答案\n" +
		"旧版单元,单词,banana,香蕉,/bəˈnɑː.nə/,,,\n"
	legacyInput := importInput{Format: "csv", Target: "personal", Data: []byte(legacyCSV)}
	legacyPlan := previewImport(t, user, legacyInput)
	if len(legacyPlan.Errors) != 0 || legacyPlan.Added != 1 || legacyPlan.NewCollections != 1 || legacyPlan.NewCourses != 0 || legacyPlan.NewSections != 0 {
		t.Fatalf("legacy template preview failed: %+v", legacyPlan)
	}
	if legacyPlan.Rows[0].Path != "旧版单元" || legacyPlan.Groups[0].Path != "旧版单元" {
		t.Fatalf("expected legacy path '旧版单元', got row=%q group=%q", legacyPlan.Rows[0].Path, legacyPlan.Groups[0].Path)
	}
	legacyRes := commitImport(t, user, legacyInput, legacyPlan, "legacy-template-commit")
	if legacyRes.Added != 1 || legacyRes.NewCollections != 1 {
		t.Fatalf("legacy commit failed: %+v", legacyRes)
	}

	// 2. 新模板：同一教材上下册均有同名 Unit 1，应正确分开而非合并，且预览返回完整路径与新建标识
	courseInput := csvImport(
		[]string{"Unit 1", "单词", "hello", "你好", "/həˈləʊ/", "", "", "", "人教 PEP", "三年级上册", "U1", "1"},
		[]string{"Unit 1", "单词", "world", "世界", "/wɜːld/", "", "", "", "人教 PEP", "三年级下册", "U1", "1"},
	)
	plan1 := previewImport(t, user, courseInput)
	if len(plan1.Errors) != 0 || plan1.Added != 2 || plan1.NewCourses != 1 || plan1.NewSections != 2 || plan1.NewCollections != 2 {
		t.Fatalf("expected 1 new course, 2 new sections, 2 new collections, got %+v", plan1)
	}
	if plan1.Rows[0].Path != "人教 PEP / 三年级上册 / Unit 1" || plan1.Rows[1].Path != "人教 PEP / 三年级下册 / Unit 1" {
		t.Fatalf("unexpected preview paths: %q, %q", plan1.Rows[0].Path, plan1.Rows[1].Path)
	}
	if !plan1.Groups[0].CourseNew || !plan1.Groups[0].SectionNew || !plan1.Groups[0].New {
		t.Fatalf("expected new flags on first group: %+v", plan1.Groups[0])
	}
	res1 := commitImport(t, user, courseInput, plan1, "course-template-first")
	if res1.Added != 2 || res1.NewCourses != 1 || res1.NewSections != 2 || res1.NewCollections != 2 || len(res1.CollectionIDs) != 2 {
		t.Fatalf("unexpected commit result: %+v", res1)
	}
	if res1.CollectionIDs[0] == res1.CollectionIDs[1] {
		t.Fatalf("expected distinct collection IDs for 3A Unit 1 and 3B Unit 1")
	}

	// 3. 再次导入到同一教材+册次下的已有 Unit 1：应匹配已有教材、册次和单元，不再新建
	appendInput := csvImport(
		[]string{"Unit 1", "单词", "morning", "早上", "/ˈmɔː.nɪŋ/", "", "", "", "人教 PEP", "三年级上册", "U1", "1"},
	)
	plan2 := previewImport(t, user, appendInput)
	if len(plan2.Errors) != 0 || plan2.Added != 1 || plan2.NewCourses != 0 || plan2.NewSections != 0 || plan2.NewCollections != 0 {
		t.Fatalf("expected match existing course/section/collection, got %+v", plan2)
	}
	if plan2.Groups[0].CourseNew || plan2.Groups[0].SectionNew || plan2.Groups[0].New || plan2.Groups[0].ID != res1.CollectionIDs[0] {
		t.Fatalf("expected matched existing 3A Unit 1 (%s), got %+v", res1.CollectionIDs[0], plan2.Groups[0])
	}
}

func TestImportTransactionRollbackOnFailure(t *testing.T) {
	s, err := openStore(t.TempDir() + "/rollback.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	owner := "u-rollback"

	// 构造一个包含新建教材、册次、卡片库和卡片的导入计划
	input := csvImport(
		[]string{"Unit 1", "单词", "cat", "猫", "", "", "", "", "外研社", "四年级上册", "U1", "1"},
	)
	rows, err := readImportFile(input)
	if err != nil {
		t.Fatal(err)
	}
	txPreview, _ := s.Begin()
	plan, err := buildImportPlan(t.Context(), txPreview, owner, input, rows, nil)
	txPreview.Rollback()
	if err != nil || len(plan.Errors) != 0 {
		t.Fatalf("buildImportPlan: %v %+v", err, plan.Errors)
	}

	// 安装触发器模拟在插入 cards 时发生数据库写入失败
	if _, err := s.Exec(`CREATE TRIGGER fail_card_insert BEFORE INSERT ON user_records WHEN NEW.kind = 'cards' BEGIN SELECT RAISE(ABORT, 'simulated failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commitImportPlanTx(tx, owner, plan); err == nil {
		tx.Rollback()
		t.Fatalf("expected commitImportPlanTx to fail on simulated card insert error")
	}
	_ = tx.Rollback()

	// 验证整批事务已回滚：courses、course_sections、collections、cards 均无残留
	var count int
	if err := s.QueryRow("SELECT COUNT(*) FROM user_records WHERE owner=?", owner).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 records after rollback, got %d", count)
	}
}

func TestTemplateImportAssignsIncrementalCardSortOrder(t *testing.T) {
	s, _ := testStore(t)
	owner := "sort-owner"
	input := csvImport(
		[]string{"Unit 1", "单词", "zebra", "斑马", "", "", "", ""},
		[]string{"Unit 1", "单词", "apple", "苹果", "", "", "", ""},
		[]string{"Unit 2", "单词", "banana", "香蕉", "", "", "", ""},
	)
	rows, err := readImportFile(input)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildImportPlan(t.Context(), tx, owner, input, rows, nil)
	_ = tx.Rollback()
	if err != nil || len(plan.Errors) != 0 {
		t.Fatalf("buildImportPlan: %v %+v", err, plan.Errors)
	}
	if len(plan.Rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(plan.Rows))
	}
	if plan.Rows[0].Card.SortOrder != 1 || plan.Rows[1].Card.SortOrder != 2 || plan.Rows[2].Card.SortOrder != 1 {
		t.Fatalf("expected sortOrder 1, 2, 1 per collection, got %d, %d, %d",
			plan.Rows[0].Card.SortOrder, plan.Rows[1].Card.SortOrder, plan.Rows[2].Card.SortOrder)
	}
}
