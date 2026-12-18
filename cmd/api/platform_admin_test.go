package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestInitAdminCLIIdempotencyAndUserConflict(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	// 首次通过 --password-stdin 初始化平台管理员
	code := runInitAdminCLI(
		[]string{"--data-dir", dir, "--username", "ops_admin", "--display-name", "平台运维", "--password-stdin"},
		strings.NewReader("Initial-Secret-2026\n"),
		&stdout, &stderr,
	)
	if code != 0 {
		t.Fatalf("first init-admin failed: code=%d stderr=%s", code, stderr.String())
	}

	// 重复执行不得修改已有平台管理员密码
	stdout.Reset()
	stderr.Reset()
	code = runInitAdminCLI(
		[]string{"--data-dir", dir, "--username", "ops_admin", "--password-stdin"},
		strings.NewReader("Different-Secret-9999\n"),
		&stdout, &stderr,
	)
	if code != 0 {
		t.Fatalf("repeat init-admin failed: code=%d stderr=%s", code, stderr.String())
	}

	s, err := openStore(dir + "/wordy.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var hash []byte
	if err := s.QueryRow("SELECT password_hash FROM platform_admins WHERE username='ops_admin'").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if bcrypt.CompareHashAndPassword(hash, []byte("Initial-Secret-2026")) != nil {
		t.Fatal("repeat init-admin modified existing admin password")
	}
	if bcrypt.CompareHashAndPassword(hash, []byte("Different-Secret-9999")) == nil {
		t.Fatal("repeat init-admin overwrote password with new value")
	}

	// 同名家庭用户已存在时，CLI 拒绝创建且不升级该家庭用户
	userHash, _ := bcrypt.GenerateFromPassword([]byte("Family-Pass-2026"), 10)
	if _, err := s.Exec(
		"INSERT INTO users(id,username,display_name,password_hash,role,created_at) VALUES('u-family','family_user','家长',?,'user',?)",
		userHash, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = runInitAdminCLI(
		[]string{"--data-dir", dir, "--username", "family_user", "--password-stdin"},
		strings.NewReader("Try-Escalate-2026\n"),
		&stdout, &stderr,
	)
	if code == 0 {
		t.Fatal("init-admin should reject username already owned by a family user")
	}
	var role string
	if err := s.QueryRow("SELECT role FROM users WHERE username='family_user'").Scan(&role); err != nil || role != "user" {
		t.Fatalf("family user role was altered: role=%q err=%v", role, err)
	}
	var adminCount int
	s.QueryRow("SELECT count(*) FROM platform_admins WHERE username='family_user'").Scan(&adminCount)
	if adminCount != 0 {
		t.Fatal("conflicting platform_admin row should not be created")
	}
}

func TestPlatformAdminCardToolsUseAdminSession(t *testing.T) {
	s, admin, family := accountServer(t)
	loginPlatformAdmin(t, s, admin, "tools_admin")
	registerAccount(t, family, "tools_family")

	const dictionaryPath = "/api/admin/dictionary?text=apple"
	const resolvePath = "/api/admin/media/resolve"
	input := map[string]string{"text": "apple", "speed": "normal"}
	if status, _, _ := family.request("GET", dictionaryPath, nil); status != 403 {
		t.Fatalf("family dictionary access through admin route: %d", status)
	}
	if status, _, _ := family.request("POST", resolvePath, input); status != 403 {
		t.Fatalf("family media access through admin route: %d", status)
	}
	if status, body, _ := admin.request("GET", dictionaryPath, nil); status != 200 {
		t.Fatalf("admin dictionary lookup: %d %s", status, body)
	}

	status, body, _ := admin.request("POST", resolvePath, input)
	var recording Media
	if status != 200 || json.Unmarshal(body, &recording) != nil || recording.ID == "" || recording.Scope != "shared" {
		t.Fatalf("admin media resolve: %d %s", status, body)
	}
	if status, body, _ := admin.request("GET", "/api/admin/media/"+recording.ID, nil); status != 200 {
		t.Fatalf("admin media status: %d %s", status, body)
	}
	if status, _, _ := family.request("GET", "/api/media/"+recording.ID, nil); status != 404 {
		t.Fatalf("admin preview granted access to a family: %d", status)
	}

	input["text"] = "A family recording"
	status, body, _ = family.request("POST", "/api/media/resolve", input)
	if status != 200 || json.Unmarshal(body, &recording) != nil || recording.ID == "" {
		t.Fatalf("family media resolve: %d %s", status, body)
	}
	if status, _, _ := admin.request("GET", "/api/admin/media/"+recording.ID, nil); status != 404 {
		t.Fatalf("admin preview accessed a family recording: %d", status)
	}
}

func TestPlatformAdminAndLegacyAdminBoundaries(t *testing.T) {
	s, adminClient, legacyClient := accountServer(t)

	// 1. /api/auth/status 不再暴露 needsAdmin
	status, body, _ := legacyClient.request("GET", "/api/auth/status", nil)
	if status != 200 || bytes.Contains(body, []byte("needsAdmin")) {
		t.Fatalf("unexpected auth status: %d %s", status, body)
	}

	// 2. 模拟旧版数据库中首位 role='admin' 的用户及其家庭学习数据与旧会话
	legacyHash, _ := bcrypt.GenerateFromPassword([]byte("Legacy-Admin-2026"), 10)
	if _, err := s.Exec(
		"INSERT INTO users(id,username,display_name,password_hash,role,created_at) VALUES('legacy-u1','old_admin','旧首位管理员',?,'admin',?)",
		legacyHash, time.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatal(err)
	}
	legacyCard := seedCards[0]
	legacyCard.ID = "legacy-family-card"
	if err := s.scope("legacy-u1").put("cards", legacyCard.ID, legacyCard); err != nil {
		t.Fatal(err)
	}
	// 旧首位 admin 登录普通会话
	if st, b, _ := legacyClient.request("POST", "/api/auth/login", map[string]string{
		"username": "old_admin", "password": "Legacy-Admin-2026",
	}); st != 200 {
		t.Fatalf("legacy user login failed: %d %s", st, b)
	}

	// 旧首位 admin 的家庭数据完整保留且可正常读取
	if st, b, _ := legacyClient.request("GET", "/api/cards", nil); st != 200 || !bytes.Contains(b, []byte("legacy-family-card")) {
		t.Fatalf("legacy user lost personal cards: %d %s", st, b)
	}
	// 现有公共库数据也完整保留
	if st, b, _ := legacyClient.request("GET", "/api/public/collections", nil); st != 200 || !bytes.Contains(b, []byte("system-starter")) {
		t.Fatalf("public library lost starter collection: %d %s", st, b)
	}

	// 旧首位 admin / 旧会话不能获得任何平台管理权限
	if st, _, _ := legacyClient.request("GET", "/api/admin/auth/me", nil); st != 401 {
		t.Fatalf("legacy admin session should not satisfy /api/admin/auth/me: %d", st)
	}
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/admin/public/cards"},
		{"GET", "/api/admin/public/collections"},
		{"GET", "/api/admin/public/collections/system-starter/export"},
		{"GET", "/api/admin/mail/settings"},
		{"POST", "/api/admin/mail/settings"},
		{"GET", "/api/admin/import/template"},
		{"POST", "/api/admin/import/preview"},
		{"GET", "/api/auth/legacy"},
		{"POST", "/api/auth/import-legacy"},
	} {
		if st, _, _ := legacyClient.request(ep.method, ep.path, map[string]any{}); st != 403 {
			t.Fatalf("legacy admin must be forbidden on %s %s, got %d", ep.method, ep.path, st)
		}
	}
	// 旧首位 admin 也不能用 /api/import/preview 导入公共库
	publicCSV := csvImport([]string{"公共", "单词", "cat", "猫", "", "", "", ""})
	publicCSV.Target = "public"
	if st, _, _ := legacyClient.request("POST", "/api/import/preview", publicCSV); st != 403 {
		t.Fatalf("legacy admin must not import public via /api/import/preview: %d", st)
	}

	// 3. 独立平台管理员会话可维护公共库、导入导出和邮件设置，但绝不可读家庭学习数据
	loginPlatformAdmin(t, s, adminClient, "platform_ops")
	if st, body, _ := adminClient.request("GET", "/api/admin/auth/me", nil); st != 200 || !bytes.Contains(body, []byte(`"platform_admin"`)) {
		t.Fatalf("admin auth/me failed: %d %s", st, body)
	}
	if st, _, _ := adminClient.request("GET", "/api/admin/public/collections", nil); st != 200 {
		t.Fatalf("platform admin cannot read public collections: %d", st)
	}
	if st, _, _ := adminClient.request("GET", "/api/admin/public/collections/system-starter/export", nil); st != 200 {
		t.Fatalf("platform admin cannot export public collection: %d", st)
	}
	if st, _, _ := adminClient.request("GET", "/api/admin/mail/settings", nil); st != 200 {
		t.Fatalf("platform admin cannot read mail settings: %d", st)
	}
	// 平台管理员不能导入 personal 目标
	personalCSV := csvImport([]string{"个人", "单词", "dog", "狗", "", "", "", ""})
	if st, _, _ := adminClient.request("POST", "/api/admin/import/preview", personalCSV); st != 403 {
		t.Fatalf("platform admin must not import personal target: %d", st)
	}

	// 平台管理员会话不可读任何家庭学习数据
	for _, path := range []string{
		"/api/auth/me",
		"/api/cards",
		"/api/collections",
		"/api/attempts",
		"/api/backup",
		"/api/practice-runs",
		"/api/media",
		"/api/sync-revision",
		"/api/collections/any/export",
	} {
		if st, _, _ := adminClient.request("GET", path, nil); st != 401 {
			t.Fatalf("platform admin session must not access family endpoint %s: got %d", path, st)
		}
	}

	// 登出平台管理员会话后立即失效
	if st, _, _ := adminClient.request("POST", "/api/admin/auth/logout", map[string]any{}); st != 200 {
		t.Fatalf("admin logout failed: %d", st)
	}
	if st, _, _ := adminClient.request("GET", "/api/admin/auth/me", nil); st != 401 {
		t.Fatalf("admin session still valid after logout: %d", st)
	}
}

func TestPlatformAdminSessionCannotUseNormalLogin(t *testing.T) {
	s, client, _ := accountServer(t)
	if _, _, err := initPlatformAdmin(s, "only_platform", "平台管理员", "Platform-Only-2026"); err != nil {
		t.Fatal(err)
	}
	// 专用平台管理员账号不能登录家庭学习端 /api/auth/login
	if st, _, _ := client.request("POST", "/api/auth/login", map[string]string{
		"username": "only_platform", "password": "Platform-Only-2026",
	}); st != 401 {
		t.Fatalf("platform admin should not be able to login to family /api/auth/login: %d", st)
	}
	var payload map[string]any
	_, body, _ := client.request("GET", "/api/auth/status", nil)
	_ = json.Unmarshal(body, &payload)
	if payload["registrationOpen"] != true {
		t.Fatalf("unexpected auth status payload: %+v", payload)
	}
}

func TestAdminPublicCardsPaginationAndCollectionCounts(t *testing.T) {
	s, _, admin := accountServer(t)
	loginPlatformAdmin(t, s, admin, "paged_admin")

	if st, body, _ := admin.request("POST", "/api/admin/public/collections", Collection{
		ID: "paged-col", Name: "分页测试集", Published: true,
	}); st != 200 {
		t.Fatalf("create collection: %d %s", st, body)
	}
	for i := 1; i <= 15; i++ {
		if st, body, _ := admin.request("POST", "/api/admin/public/cards", Card{
			ID:           fmt.Sprintf("paged-card-%02d", i),
			CollectionID: "paged-col",
			Type:         "word",
			Word:         fmt.Sprintf("word%02d", 100-i),
			Meaning:      fmt.Sprintf("词%d", i),
			SortOrder:    i,
		}); st != 200 && st != 201 {
			t.Fatalf("create card %d: %d %s", i, st, body)
		}
	}

	// 验证卡片库列表附带 cardCount
	st, colsRaw, _ := admin.request("GET", "/api/admin/public/collections?withCount=1", nil)
	if st != 200 {
		t.Fatalf("collections withCount: %d %s", st, colsRaw)
	}
	var cols []adminPublicCollectionItem
	if err := json.Unmarshal(colsRaw, &cols); err != nil {
		t.Fatalf("unmarshal cols: %v", err)
	}
	foundCount := -1
	for _, c := range cols {
		if c.ID == "paged-col" {
			foundCount = c.CardCount
		}
	}
	if foundCount != 15 {
		t.Fatalf("expected paged-col cardCount=15, got %d", foundCount)
	}

	// 验证第 1 页（每页 10 张，按 SortOrder 升序）
	st, p1Raw, _ := admin.request("GET", "/api/admin/public/cards?collectionId=paged-col&page=1&pageSize=10", nil)
	if st != 200 {
		t.Fatalf("page 1: %d %s", st, p1Raw)
	}
	var p1 adminPublicCardsPageResponse
	if err := json.Unmarshal(p1Raw, &p1); err != nil {
		t.Fatalf("unmarshal p1: %v", err)
	}
	if p1.Total != 15 || p1.TotalPages != 2 || len(p1.Items) != 10 || p1.Items[0].SortOrder != 1 || p1.Items[9].SortOrder != 10 || !p1.HasCustomSort {
		t.Fatalf("unexpected page 1 response: %+v", p1)
	}

	// 验证第 2 页（剩余 5 张）
	st, p2Raw, _ := admin.request("GET", "/api/admin/public/cards?collectionId=paged-col&page=2&pageSize=10", nil)
	if st != 200 {
		t.Fatalf("page 2: %d %s", st, p2Raw)
	}
	var p2 adminPublicCardsPageResponse
	if err := json.Unmarshal(p2Raw, &p2); err != nil {
		t.Fatalf("unmarshal p2: %v", err)
	}
	if p2.Page != 2 || len(p2.Items) != 5 || p2.Items[0].SortOrder != 11 || p2.Items[4].SortOrder != 15 {
		t.Fatalf("unexpected page 2 response: %+v", p2)
	}
}
