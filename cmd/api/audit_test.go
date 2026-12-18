package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const adminAuditLogsPath = "/api/admin/audit-logs"

func auditTestServer(t *testing.T) (*store, accountClient, accountClient) {
	t.Helper()
	s, dir := testStore(t)
	a := newAuth(s)
	root := http.NewServeMux()
	private := http.NewServeMux()
	admin := http.NewServeMux()
	a.routes(root)
	a.adminUserRoutes(admin)
	a.adminAuditRoutes(admin)
	mail := newMailService(a, dir)
	mail.routes(admin)
	a.adminLibraryRoutes(admin)
	a.adminImportRoutes(admin, nil)
	a.adminCollectionExportRoutes(admin)
	a.libraryRoutes(private)
	a.accountRoutes(private)
	a.learnerRoutes(private)
	a.importRoutes(private, nil)
	s.practiceRoutes(private)
	s.assignmentRoutes(private)
	a.collectionExportRoutes(private)
	s.routes(private)
	s.collectionRoutes(private)
	root.Handle("/api/admin/", a.requireAdmin(admin))
	root.Handle("/api/", a.require(private))
	server := httptest.NewServer(localOnly(root))
	t.Cleanup(server.Close)
	newClient := func() accountClient {
		jar, _ := cookiejar.New(nil)
		return accountClient{client: &http.Client{Jar: jar}, base: server.URL, t: t, auth: a, mail: mail}
	}
	return s, newClient(), newClient()
}

func fetchAdminAuditLogs(t *testing.T, client accountClient, query string) (auditLogPage, []byte, http.Header) {
	t.Helper()
	status, body, headers := client.request("GET", adminAuditLogsPath+query, nil)
	var page auditLogPage
	if status != 200 || json.Unmarshal(body, &page) != nil {
		t.Fatalf("list audit logs %q: %d %s", query, status, body)
	}
	return page, body, headers
}

func TestAuditLogPermissionsAndReadOnlyAPI(t *testing.T) {
	s, admin, family := auditTestServer(t)
	anonymous := accountClient{client: &http.Client{}, base: admin.base, t: t}

	if status, _, _ := anonymous.request("GET", adminAuditLogsPath, nil); status != 401 {
		t.Fatalf("anonymous GET audit-logs: got %d, want 401", status)
	}

	registerAccount(t, family, "family_audit_perm")
	if status, _, _ := family.request("GET", adminAuditLogsPath, nil); status != 403 {
		t.Fatalf("family GET audit-logs: got %d, want 403", status)
	}

	loginPlatformAdmin(t, s, admin, "platform_audit_ops")

	// 审计日志接口严格只读
	for _, method := range []string{"POST", "PATCH", "DELETE"} {
		if status, _, _ := admin.request(method, adminAuditLogsPath, map[string]any{"x": 1}); status != 405 {
			t.Fatalf("admin %s audit-logs: got %d, want 405", method, status)
		}
	}

	// 非法参数返回 400
	for _, badQuery := range []string{
		"?page=0",
		"?pageSize=0",
		"?pageSize=101",
		"?dateFrom=not-a-date",
		"?dateTo=2026-99-99",
		"?dateFrom=2026-12-04&dateTo=2026-12-03",
		"?actorType=guest",
		"?actor=" + strings.Repeat("a", 101),
		"?target=" + strings.Repeat("b", 101),
	} {
		if status, _, _ := admin.request("GET", adminAuditLogsPath+badQuery, nil); status != 400 {
			t.Fatalf("invalid query %q: got %d, want 400", badQuery, status)
		}
	}

	page, _, headers := fetchAdminAuditLogs(t, admin, "")
	if headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", headers.Get("Cache-Control"))
	}
	// 普通注册与登录不产生审计日志
	if page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("expected 0 logs after ordinary register/login, got %+v", page)
	}
}

func TestAuditLogPersonalMutationsAndRedaction(t *testing.T) {
	s, admin, family := auditTestServer(t)
	loginPlatformAdmin(t, s, admin, "platform_audit_ops")
	user := registerAccount(t, family, "private_parent")

	// 1. 个人卡片库：新建 -> 更新 -> 归档 -> 取消归档 -> 软删除(带级联解绑卡片) -> 恢复
	const secretColName = "秘密家庭词单XYZ"
	const secretColDesc = "绝不能泄露的私有描述999"
	col := Collection{ID: "priv-col-1", Name: secretColName, Description: secretColDesc}
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("create collection: %d %s", status, body)
	}
	// 相同数据重复提交 -> no-op，不增加日志
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("noop collection: %d %s", status, body)
	}
	// 个人卡片：新建 -> 更新(仅私密字段) -> 重复提交(no-op)
	const secretWord = "supersecretword"
	const secretMeaning = "绝对机密中文释义"
	const secretExample = "This is a private family example sentence."
	card := Card{
		ID:           "priv-card-1",
		CollectionID: col.ID,
		Word:         secretWord,
		Meaning:      secretMeaning,
		Example:      secretExample,
		Type:         "word",
	}
	if status, body, _ := family.request("POST", "/api/cards", card); status != 201 {
		t.Fatalf("create card: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/cards", card); status != 201 {
		t.Fatalf("noop card: %d %s", status, body)
	}
	card.Meaning = "修改后的机密释义"
	if status, body, _ := family.request("POST", "/api/cards", card); status != 201 {
		t.Fatalf("update card: %d %s", status, body)
	}
	// 归档、取消归档、删除(级联解绑 priv-card-1)、恢复
	col.Archived = true
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("archive collection: %d %s", status, body)
	}
	col.Archived = false
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("unarchive collection: %d %s", status, body)
	}
	col.Deleted = true
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("delete collection: %d %s", status, body)
	}
	// 未带 restore=true 的写入被已删除保护忽略 -> 不产生日志
	col.Deleted = false
	col.Restore = false
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("ignored restore collection: %d %s", status, body)
	}
	col.Restore = true
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("restore collection: %d %s", status, body)
	}

	const privateLabel = "家庭私有标签ABC"
	col.Restore = false
	col.Labels = []string{privateLabel}
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("label collection: %d %s", status, body)
	}
	col.Labels = nil
	if status, body, _ := family.request("POST", "/api/collections", col); status != 200 {
		t.Fatalf("save collection from older client: %d %s", status, body)
	}

	// 2. 学习档案：新建 -> 更新私密姓名 -> 归档 -> 重复归档(no-op) -> 恢复
	const secretChildName = "保密儿童真实姓名小明"
	status, body, _ := family.request("POST", "/api/learners", map[string]any{
		"name":          secretChildName,
		"avatarOrColor": "#ff0000",
		"roleType":      "child",
	})
	if status != 201 {
		t.Fatalf("create learner: %d %s", status, body)
	}
	var learner Learner
	_ = json.Unmarshal(body, &learner)
	if status, body, _ := family.request("PATCH", "/api/learners/"+learner.ID, map[string]any{
		"name": "新保密姓名小红",
	}); status != 200 {
		t.Fatalf("update learner: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/learners/"+learner.ID+"/archive", map[string]any{"archived": true}); status != 200 {
		t.Fatalf("archive learner: %d %s", status, body)
	}
	// 重复归档 -> no-op
	if status, body, _ := family.request("POST", "/api/learners/"+learner.ID+"/archive", map[string]any{"archived": true}); status != 200 {
		t.Fatalf("noop archive learner: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/learners/"+learner.ID+"/archive", map[string]any{"archived": false}); status != 200 {
		t.Fatalf("unarchive learner: %d %s", status, body)
	}

	// 3. 个人学习尝试（POST /api/attempts）和校验失败（400）均不产生日志
	if status, _, _ := family.request("POST", "/api/cards", Card{ID: "bad-card"}); status != 400 {
		t.Fatalf("expected 400 for invalid card, got %d", status)
	}
	if status, body, _ := family.request("POST", "/api/attempts", Attempt{
		ID:        "att-audit-1",
		CardID:    card.ID,
		LearnerID: learner.ID,
		Mode:      "translate",
		Answer:    secretWord,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}); status != 200 {
		t.Fatalf("save attempt: %d %s", status, body)
	}

	// 查询所有日志，验证私密内容零泄露、字段名准确、级联副作用准确、操作人可信
	page, rawBody, _ := fetchAdminAuditLogs(t, admin, "?pageSize=50")
	bodyText := string(rawBody)
	for _, forbidden := range []string{
		secretColName, secretColDesc, secretWord, secretMeaning, secretExample,
		"修改后的机密释义", secretChildName, "新保密姓名小红", privateLabel,
	} {
		if strings.Contains(bodyText, forbidden) {
			t.Fatalf("private content %q leaked in audit logs: %s", forbidden, bodyText)
		}
	}

	// 验证删除卡片库日志记录了真实解绑卡片数 detachedCards=1
	var foundColDelete, foundCardUpdate, foundLearnerUpdate bool
	for _, item := range page.Items {
		if item.ActorType != "family" || item.ActorID != user.ID || item.ActorName != user.Username || item.SessionMode != "parent" {
			t.Fatalf("unexpected actor info: %+v", item)
		}
		if item.Module == "collections" && item.Action == "delete" && item.TargetID == col.ID {
			foundColDelete = true
			if item.Details["detachedCards"] != float64(1) {
				t.Fatalf("expected detachedCards=1, got %+v", item.Details)
			}
		}
		if item.Module == "cards" && item.Action == "update" && item.TargetID == card.ID {
			foundCardUpdate = true
			if !reflect.DeepEqual(item.ChangedFields, []string{"meaning"}) {
				t.Fatalf("expected changedFields=[meaning], got %v", item.ChangedFields)
			}
			if _, hasChanges := item.Details["changes"]; hasChanges {
				t.Fatalf("private card meaning update should be field-name-only, got %+v", item.Details)
			}
		}
		if item.Module == "learners" && item.Action == "update" && item.TargetID == learner.ID {
			foundLearnerUpdate = true
			if !reflect.DeepEqual(item.ChangedFields, []string{"name"}) {
				t.Fatalf("expected learner changedFields=[name], got %v", item.ChangedFields)
			}
		}
	}
	if !foundColDelete || !foundCardUpdate || !foundLearnerUpdate {
		t.Fatalf("missing expected audit items: colDelete=%v cardUpdate=%v learnerUpdate=%v", foundColDelete, foundCardUpdate, foundLearnerUpdate)
	}

	labelsPage, _, _ := fetchAdminAuditLogs(t, admin, "?module=collections&action=update&target="+col.ID)
	if labelsPage.Total != 1 || !slices.Equal(labelsPage.Items[0].ChangedFields, []string{"labels"}) {
		t.Fatalf("expected exactly one collection label change, got %+v", labelsPage.Items)
	}
}

func TestAuditLogAdminPublicUsersAndSMTP(t *testing.T) {
	s, admin, family := auditTestServer(t)
	platform := loginPlatformAdmin(t, s, admin, "platform_audit_ops")
	user := registerAccount(t, family, "target_family_audit")

	// 1. 公共教材、册次、卡片库、卡片创建与发布/取消发布
	if status, body, _ := admin.request("POST", "/api/admin/public/courses", Course{ID: "pub-course-1", Name: "人教版小学英语"}); status != 200 {
		t.Fatalf("create public course: %d %s", status, body)
	}
	publishedFalse := false
	publishedTrue := true
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{
		ID: "pub-sec-1", CourseID: "pub-course-1", Name: "三年级上册", Published: &publishedFalse,
	}); status != 200 {
		t.Fatalf("create public section: %d %s", status, body)
	}
	pubCol := Collection{
		ID: "pub-col-1", Name: "Unit 1 Hello", CourseSectionID: "pub-sec-1", Published: false,
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", pubCol); status != 200 {
		t.Fatalf("create public collection: %d %s", status, body)
	}
	// 发布公共卡片库
	pubCol.Published = true
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", pubCol); status != 200 {
		t.Fatalf("publish public collection: %d %s", status, body)
	}
	// 发布公共册次 -> 取消发布
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{
		ID: "pub-sec-1", CourseID: "pub-course-1", Name: "三年级上册", Published: &publishedTrue,
	}); status != 200 {
		t.Fatalf("publish public section: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{
		ID: "pub-sec-1", CourseID: "pub-course-1", Name: "三年级上册", Published: &publishedFalse,
	}); status != 200 {
		t.Fatalf("unpublish public section: %d %s", status, body)
	}
	// 2. 家庭用户停用 -> 重复停用(no-op) -> 启用 -> 重复启用(no-op)
	statusPath := adminUsersPath + "/" + user.ID + "/status"
	for _, disabled := range []bool{true, true, false, false} {
		if status, body, _ := admin.request("PATCH", statusPath, map[string]bool{"disabled": disabled}); status != 200 {
			t.Fatalf("set user disabled=%v: %d %s", disabled, status, body)
		}
	}
	// 3. SMTP 设置：首次保存 -> 无变更重复保存(no-op) -> 更新 host 和授权码
	const secretSMTPPass1 = "Smtp-Secret-Pass-111!"
	const secretSMTPPass2 = "Smtp-Secret-Pass-222!"
	const secretSMTPUser = "secret-smtp-login@corp.test"
	smtpPayload := map[string]any{
		"host":     "smtp.example.com",
		"port":     465,
		"tls":      "tls",
		"username": secretSMTPUser,
		"from":     "noreply@example.com",
		"password": secretSMTPPass1,
	}
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", smtpPayload); status != 200 {
		t.Fatalf("save smtp 1: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", smtpPayload); status != 200 {
		t.Fatalf("save identical smtp config: %d %s", status, body)
	}
	// 相同配置且不传 password -> no-op
	smtpNoop := map[string]any{
		"host":     "smtp.example.com",
		"port":     465,
		"tls":      "tls",
		"username": secretSMTPUser,
		"from":     "noreply@example.com",
		"password": "",
	}
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", smtpNoop); status != 200 {
		t.Fatalf("save smtp noop: %d %s", status, body)
	}
	// 更新 port 与 password
	smtpUpdate := map[string]any{
		"host":     "smtp.example.com",
		"port":     587,
		"tls":      "starttls",
		"username": secretSMTPUser,
		"from":     "noreply@example.com",
		"password": secretSMTPPass2,
	}
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", smtpUpdate); status != 200 {
		t.Fatalf("save smtp update: %d %s", status, body)
	}

	// 验证审计日志与脱敏
	page, rawBody, _ := fetchAdminAuditLogs(t, admin, "?actorType=platform&pageSize=50")
	bodyText := string(rawBody)
	for _, secret := range []string{secretSMTPPass1, secretSMTPPass2, secretSMTPUser} {
		if strings.Contains(bodyText, secret) {
			t.Fatalf("SMTP credential %q leaked in audit logs: %s", secret, bodyText)
		}
	}

	// 验证筛选：users 模块应恰好只有 2 条记录（1 次 disable，1 次 enable）
	usersPage, _, _ := fetchAdminAuditLogs(t, admin, "?module=users")
	if usersPage.Total != 2 {
		t.Fatalf("expected 2 user status audit logs (deduping no-ops), got %d: %+v", usersPage.Total, usersPage.Items)
	}
	if usersPage.Items[0].Action != "enable" || usersPage.Items[1].Action != "disable" {
		t.Fatalf("expected newest-first [enable, disable], got [%s, %s]", usersPage.Items[0].Action, usersPage.Items[1].Action)
	}
	if usersPage.Items[1].Details["sessionsRevoked"] != float64(1) {
		t.Fatalf("expected sessionsRevoked=1 on disable, got %+v", usersPage.Items[1].Details)
	}

	// 验证筛选：mail 模块应恰好只有 2 条记录（create + update，无 no-op）
	mailPage, _, _ := fetchAdminAuditLogs(t, admin, "?module=mail")
	if mailPage.Total != 2 {
		t.Fatalf("expected 2 mail audit logs, got %d: %+v", mailPage.Total, mailPage.Items)
	}
	if mailPage.Items[0].Action != "update" || mailPage.Items[1].Action != "create" {
		t.Fatalf("unexpected mail actions: %+v", mailPage.Items)
	}
	if !slices.Contains(mailPage.Items[0].ChangedFields, "password") || mailPage.Items[0].Details["passwordUpdated"] != true {
		t.Fatalf("expected password field and passwordUpdated=true, got %+v", mailPage.Items[0])
	}

	// 验证公共卡片库与册次 publish / unpublish
	pubPublishPage, _, _ := fetchAdminAuditLogs(t, admin, "?action=publish")
	if pubPublishPage.Total != 2 {
		t.Fatalf("expected 2 publish logs (collection + section), got %d", pubPublishPage.Total)
	}
	for _, item := range page.Items {
		if item.ActorID != platform.ID || item.ActorType != "platform" {
			t.Fatalf("unexpected platform actor: %+v", item)
		}
	}
}

func TestAuditLogTransactionalRollback(t *testing.T) {
	s, admin, family := auditTestServer(t)
	loginPlatformAdmin(t, s, admin, "platform_audit_ops")
	user := registerAccount(t, family, "rollback_parent")

	// 场景 A：审计表写入失败时，业务写入必须一并回滚
	if _, err := s.Exec(`CREATE TRIGGER fail_audit_insert BEFORE INSERT ON audit_logs
		BEGIN SELECT RAISE(ABORT, 'simulated audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := admin.request("PATCH", adminUsersPath+"/"+user.ID+"/status", map[string]bool{"disabled": true}); status != 500 {
		t.Fatalf("expected 500 when audit insert fails, got %d", status)
	}
	if page := fetchAdminFamilyUsers(t, admin, ""); len(page.Users) != 1 || page.Users[0].Disabled {
		t.Fatalf("business mutation was not rolled back on audit failure: %+v", page)
	}
	if status, _, _ := family.request("POST", "/api/cards", Card{ID: "rb-card", Word: "apple", Meaning: "苹果", Type: "word"}); status != 500 {
		t.Fatalf("expected 500 for card save when audit fails, got %d", status)
	}
	var card Card
	if err := s.scope(user.ID).get("cards", "rb-card", &card); err == nil {
		t.Fatalf("card was persisted despite audit rollback: %+v", card)
	}
	if _, err := s.Exec("DROP TRIGGER fail_audit_insert"); err != nil {
		t.Fatal(err)
	}

	// 场景 B：业务事务失败回滚时，审计表不得留存脏日志
	if _, err := s.Exec(`CREATE TRIGGER fail_session_delete BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(ABORT, 'simulated business failure'); END`); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := admin.request("PATCH", adminUsersPath+"/"+user.ID+"/status", map[string]bool{"disabled": true}); status != 500 {
		t.Fatalf("expected 500 when business trigger fails, got %d", status)
	}
	if _, err := s.Exec("DROP TRIGGER fail_session_delete"); err != nil {
		t.Fatal(err)
	}
	auditPage, _, _ := fetchAdminAuditLogs(t, admin, "")
	if auditPage.Total != 0 {
		t.Fatalf("expected 0 audit logs after rolled-back mutations, got %+v", auditPage)
	}
}

func TestAuditLogBulkOperationsAssignmentsPapersAndFilters(t *testing.T) {
	s, admin, family := auditTestServer(t)
	loginPlatformAdmin(t, s, admin, "platform_audit_ops")
	user := registerAccount(t, family, "bulk_parent")

	// 1. 公共卡片库复制 + 幂等重试不重复记日志
	copyReq := map[string]string{"requestId": "copy-req-12345678"}
	if status, body, _ := family.request("POST", "/api/public/collections/system-starter/copy", copyReq); status != 201 {
		t.Fatalf("copy public collection: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/public/collections/system-starter/copy", copyReq); status != 200 {
		t.Fatalf("replay copy public collection: %d %s", status, body)
	}
	copyLogs, _, _ := fetchAdminAuditLogs(t, admin, "?module=collections&action=copy")
	if copyLogs.Total != 1 || copyLogs.Items[0].Details["copiedCards"] != float64(len(seedCards)) {
		t.Fatalf("expected 1 copy log with %d cards, got %+v", len(seedCards), copyLogs)
	}

	// 2. 模板导入：preview 不记日志；commit 记 1 条汇总；同 requestId 重试不重复
	csvData := "卡片库,类型,英文,中文\n导入词单A,单词,banana,香蕉\n导入词单A,单词,cherry,樱桃\n"
	previewReq := map[string]any{
		"format": "csv",
		"data":   []byte(csvData),
		"target": "personal",
	}
	status, previewBody, _ := family.request("POST", "/api/import/preview", previewReq)
	if status != 200 {
		t.Fatalf("import preview: %d %s", status, previewBody)
	}
	var plan importPlan
	_ = json.Unmarshal(previewBody, &plan)
	if logs, _, _ := fetchAdminAuditLogs(t, admin, "?module=imports"); logs.Total != 0 {
		t.Fatalf("import preview must not create audit logs, got %+v", logs)
	}
	commitReq := map[string]any{
		"format":      "csv",
		"data":        []byte(csvData),
		"target":      "personal",
		"previewHash": plan.Hash,
		"requestId":   "import-req-12345678",
	}
	if status, body, _ := family.request("POST", "/api/import/commit", commitReq); status != 201 {
		t.Fatalf("import commit: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/import/commit", commitReq); status != 200 {
		t.Fatalf("import commit retry: %d %s", status, body)
	}
	importLogs, _, _ := fetchAdminAuditLogs(t, admin, "?module=imports")
	if importLogs.Total != 1 || importLogs.Items[0].Details["added"] != float64(2) {
		t.Fatalf("expected 1 import log with added=2, got %+v", importLogs)
	}

	// 3. 备份恢复：首次恢复记 1 条汇总；重复恢复相同备份(0 行插入)不记日志
	backupPayload := map[string]any{
		"version": 1,
		"collections": []Collection{
			{ID: "bk-col-1", Name: "私有备份卡片库"},
		},
		"cards": []Card{
			{ID: "bk-card-1", CollectionID: "bk-col-1", Word: "orange", Meaning: "橙子", Type: "word"},
		},
	}
	if status, body, _ := family.request("POST", "/api/restore", backupPayload); status != 200 {
		t.Fatalf("backup restore 1: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/restore", backupPayload); status != 200 {
		t.Fatalf("backup restore noop: %d %s", status, body)
	}
	backupLogs, _, _ := fetchAdminAuditLogs(t, admin, "?module=backups")
	if backupLogs.Total != 1 || backupLogs.Items[0].Details["addedCollections"] != float64(1) || backupLogs.Items[0].Details["addedCards"] != float64(1) {
		t.Fatalf("expected 1 backup_restore log with 1 col & 1 card, got %+v", backupLogs)
	}

	// 4. 家庭任务创建 + 幂等重试 + 撤回 + 重复撤回(no-op)
	learners, err := s.listLearners(user.ID)
	if err != nil || len(learners) == 0 {
		t.Fatalf("list learners: %v", err)
	}
	assignReq := map[string]any{
		"title":         "私密家庭作业标题",
		"collectionIds": []string{"bk-col-1"},
		"learnerIds":    []string{learners[0].ID},
		"counts":        map[string]int{"translate": 1},
		"requestId":     "assign-req-1234567890",
	}
	if status, body, _ := family.request("POST", "/api/assignments", assignReq); status != 201 {
		t.Fatalf("create assignment: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/assignments", assignReq); status != 200 {
		t.Fatalf("replay create assignment: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/assignments/assign-req-1234567890/withdraw", nil); status != 200 {
		t.Fatalf("withdraw assignment: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/assignments/assign-req-1234567890/withdraw", nil); status != 200 {
		t.Fatalf("noop withdraw assignment: %d %s", status, body)
	}
	assignLogs, assignRaw, _ := fetchAdminAuditLogs(t, admin, "?module=assignments")
	if assignLogs.Total != 2 || assignLogs.Items[0].Action != "withdraw" || assignLogs.Items[1].Action != "create" {
		t.Fatalf("expected 2 assignment logs [withdraw, create], got %+v", assignLogs)
	}
	if strings.Contains(string(assignRaw), "私密家庭作业标题") {
		t.Fatalf("assignment private title leaked: %s", assignRaw)
	}

	// 5. 练习卷组卷：preview 不记，create 记 1 条且带受信任 learnerId，重试不重复
	paperCfg := practiceConfig{
		Title:        "私密练习卷名称",
		CollectionID: "bk-col-1",
		Scope:        "all",
		Selection:    "random",
		Counts:       map[string]int{"translate": 1},
	}
	pPreviewStatus, pPreviewBody, _ := family.request("POST", "/api/practice-papers/preview", paperCfg)
	if pPreviewStatus != 200 {
		t.Fatalf("practice preview: %d %s", pPreviewStatus, pPreviewBody)
	}
	var previewPaper struct {
		Questions   []practicePick `json:"questions"`
		PreviewHash string         `json:"previewHash"`
	}
	_ = json.Unmarshal(pPreviewBody, &previewPaper)
	paperReq := practiceCreateInput{
		Config:      paperCfg,
		Questions:   previewPaper.Questions,
		PreviewHash: previewPaper.PreviewHash,
		RequestID:   "paper-req-1234567890",
	}
	if status, body, _ := family.request("POST", "/api/practice-papers", paperReq); status != 201 {
		t.Fatalf("create paper: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/practice-papers", paperReq); status != 201 {
		t.Fatalf("replay create paper: %d %s", status, body)
	}
	paperLogs, paperRaw, _ := fetchAdminAuditLogs(t, admin, "?module=papers")
	if paperLogs.Total != 1 || paperLogs.Items[0].LearnerID != learners[0].ID {
		t.Fatalf("expected 1 paper log with learnerId=%s, got %+v", learners[0].ID, paperLogs)
	}
	if strings.Contains(string(paperRaw), "私密练习卷名称") {
		t.Fatalf("paper private title leaked: %s", paperRaw)
	}

	// 6. 公共册次一键添加（首次添加记 1 条汇总，重复添加无新单元为 no-op，不重复记日志）
	pubTrue := true
	if status, body, _ := admin.request("POST", "/api/admin/public/courses", Course{ID: "pub-c-add", Name: "外研社英语"}); status != 200 {
		t.Fatalf("create pub course: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{ID: "pub-s-add", CourseID: "pub-c-add", Name: "四年级上册", Published: &pubTrue}); status != 200 {
		// 先不发布，挂接卡片库后再发布
		pubFalse := false
		if status, body, _ = admin.request("POST", "/api/admin/public/course-sections", CourseSection{ID: "pub-s-add", CourseID: "pub-c-add", Name: "四年级上册", Published: &pubFalse}); status != 200 {
			t.Fatalf("create pub section: %d %s", status, body)
		}
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", Collection{ID: "pub-u-add", Name: "Module 1", CourseSectionID: "pub-s-add", Published: true}); status != 200 {
		t.Fatalf("create pub unit: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/cards", Card{ID: "pub-card-add", CollectionID: "pub-u-add", Word: "hello", Meaning: "你好", Type: "word"}); status != 201 {
		t.Fatalf("create pub card: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", CourseSection{ID: "pub-s-add", CourseID: "pub-c-add", Name: "四年级上册", Published: &pubTrue}); status != 200 {
		t.Fatalf("publish pub section: %d %s", status, body)
	}
	if status, body, _ := family.request("POST", "/api/public/sections/pub-s-add/add", map[string]string{"requestId": "sec-add-12345678"}); status != 200 {
		t.Fatalf("add public section: %d %s", status, body)
	}
	// 同 requestId 重放不重复记日志
	if status, body, _ := family.request("POST", "/api/public/sections/pub-s-add/add", map[string]string{"requestId": "sec-add-12345678"}); status != 200 {
		t.Fatalf("replay add public section: %d %s", status, body)
	}
	// 新 requestId 但无新单元 -> no-op 不记日志
	if status, body, _ := family.request("POST", "/api/public/sections/pub-s-add/add", map[string]string{"requestId": "sec-add-87654321"}); status != 200 {
		t.Fatalf("noop add public section: %d %s", status, body)
	}
	secCopyLogs, _, _ := fetchAdminAuditLogs(t, admin, "?module=textbooks&action=copy")
	if secCopyLogs.Total != 1 || secCopyLogs.Items[0].Details["copiedUnits"] != float64(1) || secCopyLogs.Items[0].Details["copiedCards"] != float64(1) {
		t.Fatalf("expected 1 section copy log with 1 unit & 1 card, got %+v", secCopyLogs)
	}

	// 7. 验证日期、操作人、目标、分页筛选
	today := time.Now().UTC().Format("2006-01-02")
	filtered, _, _ := fetchAdminAuditLogs(t, admin, "?dateFrom="+today+"&dateTo="+today+"&actor="+url.QueryEscape(user.Username)+"&target="+url.QueryEscape("assign-req-1234567890"))
	if filtered.Total != 2 {
		t.Fatalf("expected 2 filtered logs for assignment target, got %+v", filtered)
	}
	page1, _, _ := fetchAdminAuditLogs(t, admin, "?page=1&pageSize=2")
	page2, _, _ := fetchAdminAuditLogs(t, admin, "?page=2&pageSize=2")
	if len(page1.Items) != 2 || len(page2.Items) != 2 || page1.Items[0].ID <= page1.Items[1].ID || page1.Items[1].ID <= page2.Items[0].ID {
		t.Fatalf("pagination or newest-first ordering broken: p1=%+v p2=%+v", page1.Items, page2.Items)
	}
}
