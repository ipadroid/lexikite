package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestCourseCatalogOwnerIsolationAndPublicScope(t *testing.T) {
	s, userA, userB := accountServer(t)
	registerAccount(t, userA, "catalog_user_a")
	registerAccount(t, userB, "catalog_user_b")

	// 账号 A 在自己的家庭空间创建教材和册次
	courseA := Course{ID: "course-a", Name: "人教版英语", Publisher: "PEP", Stage: "小学", SortOrder: 1}
	if status, body, _ := userA.request("POST", "/api/courses", courseA); status != 200 {
		t.Fatalf("create course A: %d %s", status, body)
	}
	sectionA := CourseSection{ID: "sec-a1", CourseID: courseA.ID, Name: "三年级上册", Code: "3A", SortOrder: 1}
	if status, body, _ := userA.request("POST", "/api/course-sections", sectionA); status != 200 {
		t.Fatalf("create section A: %d %s", status, body)
	}

	// 账号 B 不能在账号 A 的教材下创建册次
	if status, _, _ := userB.request("POST", "/api/course-sections", CourseSection{
		ID: "sec-cross", CourseID: courseA.ID, Name: "跨 owner 册次", SortOrder: 1,
	}); status != 400 {
		t.Fatalf("expected 400 for cross-owner section creation, got %d", status)
	}

	// 账号 B 不能将自己的卡片库挂接到账号 A 的册次
	if status, _, _ := userB.request("POST", "/api/collections", Collection{
		ID: "col-b-cross", Name: "B 的集合", CourseSectionID: sectionA.ID, UnitCode: "Unit 1", SortOrder: 1,
	}); status != 400 {
		t.Fatalf("expected 400 for cross-owner collection assignment, got %d", status)
	}

	// 账号 B 创建自己的卡片库，账号 A 尝试批量挂接账号 B 的卡片库 -> 必须拒绝并回滚
	if status, body, _ := userB.request("POST", "/api/collections", Collection{ID: "col-b1", Name: "B 集合1"}); status != 200 {
		t.Fatalf("create col-b1: %d %s", status, body)
	}
	if status, body, _ := userA.request("POST", "/api/collections", Collection{ID: "col-a1", Name: "A 集合1"}); status != 200 {
		t.Fatalf("create col-a1: %d %s", status, body)
	}
	if status, _, _ := userA.request("POST", "/api/course-sections/"+sectionA.ID+"/collections", batchAssignCollectionsRequest{
		Items: []sectionCollectionItem{
			{CollectionID: "col-a1", UnitCode: "Unit 1", SortOrder: 1},
			{CollectionID: "col-b1", UnitCode: "Unit 2", SortOrder: 2},
		},
	}); status != 400 {
		t.Fatalf("expected 400 for batch assign containing cross-owner collection, got %d", status)
	}
	// 验证事务回滚：col-a1 仍未挂接
	_, rawCols, _ := userA.request("GET", "/api/collections", nil)
	var adminCols []Collection
	_ = json.Unmarshal(rawCols, &adminCols)
	if len(adminCols) != 1 || adminCols[0].CourseSectionID != "" {
		t.Fatalf("expected col-a1 rollback to unassigned, got %+v", adminCols)
	}

	// 首位注册的普通家庭账号和后续家庭账号均无权访问公共目录管理接口
	pubCourse := Course{ID: "pub-course-1", Name: "公共新概念", SortOrder: 1}
	if status, _, _ := userA.request("POST", "/api/admin/public/courses", pubCourse); status != 401 && status != 403 {
		t.Fatalf("expected 401/403 for first family user public course write, got %d", status)
	}
	if status, _, _ := userB.request("GET", "/api/admin/public/course-catalog", nil); status != 401 && status != 403 {
		t.Fatalf("expected 401/403 for non-admin public catalog, got %d", status)
	}

	// 独立平台管理员会话可在 @public 下创建教材、册次并挂接公共卡片库
	adminJar, _ := cookiejar.New(nil)
	platformAdmin := accountClient{client: &http.Client{Jar: adminJar}, base: userA.base, t: t, auth: userA.auth, mail: userA.mail}
	loginPlatformAdmin(t, s, platformAdmin, "catalog_platform_admin")

	if status, body, _ := platformAdmin.request("POST", "/api/admin/public/courses", pubCourse); status != 200 {
		t.Fatalf("create public course: %d %s", status, body)
	}
	pubSection := CourseSection{ID: "pub-sec-1", CourseID: pubCourse.ID, Name: "第一册", SortOrder: 1}
	if status, body, _ := platformAdmin.request("POST", "/api/admin/public/course-sections", pubSection); status != 200 {
		t.Fatalf("create public section: %d %s", status, body)
	}
	if status, body, _ := platformAdmin.request("POST", "/api/admin/public/course-sections/"+pubSection.ID+"/collections", batchAssignCollectionsRequest{
		Items: []sectionCollectionItem{
			{CollectionID: "system-starter", UnitCode: "Starter", SortOrder: 1},
		},
	}); status != 200 {
		t.Fatalf("assign public starter collection: %d %s", status, body)
	}
	// 平台管理员读取公共目录树，应只含 @public 数据，不含家庭空间 course-a
	status, pubCatalogRaw, _ := platformAdmin.request("GET", "/api/admin/public/course-catalog", nil)
	if status != 200 {
		t.Fatalf("get public catalog: %d %s", status, pubCatalogRaw)
	}
	var pubCatalog courseCatalogResponse
	if err := json.Unmarshal(pubCatalogRaw, &pubCatalog); err != nil {
		t.Fatalf("unmarshal public catalog: %v", err)
	}
	if len(pubCatalog.Courses) != 1 || pubCatalog.Courses[0].ID != pubCourse.ID || len(pubCatalog.Courses[0].Sections) != 1 || len(pubCatalog.Courses[0].Sections[0].Collections) != 1 || pubCatalog.Courses[0].Sections[0].Collections[0].ID != "system-starter" {
		t.Fatalf("unexpected public catalog: %+v", pubCatalog)
	}
	// 平台管理员会话不能访问家庭学习目录接口
	if status, _, _ := platformAdmin.request("GET", "/api/course-catalog", nil); status != 401 {
		t.Fatalf("expected 401 for platform admin accessing family course catalog, got %d", status)
	}
}

func TestCourseCatalogOrderingBatchAssignRemoveAndDeletePreservesCards(t *testing.T) {
	_, client, _ := accountServer(t)
	registerAccount(t, client, "catalog_order_user")

	// 创建教材和两个册次（故意乱序）
	if status, body, _ := client.request("POST", "/api/courses", Course{ID: "c1", Name: "外研版", SortOrder: 1}); status != 200 {
		t.Fatalf("create course: %d %s", status, body)
	}
	if status, body, _ := client.request("POST", "/api/course-sections", CourseSection{ID: "s2", CourseID: "c1", Name: "四年级下册", SortOrder: 20}); status != 200 {
		t.Fatalf("create s2: %d %s", status, body)
	}
	if status, body, _ := client.request("POST", "/api/course-sections", CourseSection{ID: "s1", CourseID: "c1", Name: "四年级上册", SortOrder: 10}); status != 200 {
		t.Fatalf("create s1: %d %s", status, body)
	}

	// 验证册次按 sortOrder 升序返回
	_, rawSecs, _ := client.request("GET", "/api/course-sections?courseId=c1", nil)
	var secs []CourseSection
	_ = json.Unmarshal(rawSecs, &secs)
	if len(secs) != 2 || secs[0].ID != "s1" || secs[1].ID != "s2" {
		t.Fatalf("expected sections [s1, s2], got %+v", secs)
	}

	// 重排册次为 [s2, s1]
	if status, body, _ := client.request("POST", "/api/courses/c1/sections/reorder", reorderSectionsRequest{
		SectionIDs: []string{"s2", "s1"},
	}); status != 200 {
		t.Fatalf("reorder sections: %d %s", status, body)
	}
	_, rawSecs, _ = client.request("GET", "/api/course-sections?courseId=c1", nil)
	_ = json.Unmarshal(rawSecs, &secs)
	if len(secs) != 2 || secs[0].ID != "s2" || secs[1].ID != "s1" {
		t.Fatalf("expected reordered sections [s2, s1], got %+v", secs)
	}

	// 创建已有卡片库和卡片
	for _, col := range []Collection{
		{ID: "u1", Name: "第一单元"},
		{ID: "u2", Name: "第二单元"},
		{ID: "u3", Name: "第三单元"},
	} {
		if status, body, _ := client.request("POST", "/api/collections", col); status != 200 {
			t.Fatalf("create collection %s: %d %s", col.ID, status, body)
		}
	}
	card := Card{ID: "card-keep-1", CollectionID: "u1", Word: "banana", Meaning: "香蕉", Type: "word"}
	if status, body, _ := client.request("POST", "/api/cards", card); status != 201 {
		t.Fatalf("create card: %d %s", status, body)
	}

	// 批量挂接 u2(sort=20), u1(sort=10) 到 s1
	if status, body, _ := client.request("POST", "/api/course-sections/s1/collections", batchAssignCollectionsRequest{
		Items: []sectionCollectionItem{
			{CollectionID: "u2", UnitCode: "Unit 2", SortOrder: 20},
			{CollectionID: "u1", UnitCode: "Unit 1", SortOrder: 10},
		},
	}); status != 200 {
		t.Fatalf("batch assign: %d %s", status, body)
	}

	// 验证目录树排序：s1 下 [u1, u2]，未归类 [u3]
	_, catalogRaw, _ := client.request("GET", "/api/course-catalog", nil)
	var catalog courseCatalogResponse
	_ = json.Unmarshal(catalogRaw, &catalog)
	if len(catalog.Courses) != 1 || len(catalog.Courses[0].Sections) != 2 {
		t.Fatalf("unexpected catalog structure: %+v", catalog)
	}
	s1Node := catalog.Courses[0].Sections[1]
	if s1Node.ID != "s1" || len(s1Node.Collections) != 2 || s1Node.Collections[0].ID != "u1" || s1Node.Collections[1].ID != "u2" {
		t.Fatalf("expected s1 collections [u1, u2], got %+v", s1Node.Collections)
	}
	if len(catalog.UnassignedCollections) != 1 || catalog.UnassignedCollections[0].ID != "u3" {
		t.Fatalf("expected unassigned [u3], got %+v", catalog.UnassignedCollections)
	}

	// 批量移出 u2，测试失败回滚：包含不属于 s1 的 u3 时必须整体回滚
	if status, _, _ := client.request("POST", "/api/course-sections/s1/collections/remove", batchRemoveCollectionsRequest{
		CollectionIDs: []string{"u2", "u3"},
	}); status != 400 {
		t.Fatalf("expected 400 when removing collection not in section, got %d", status)
	}
	// 正常移出 u2
	if status, body, _ := client.request("POST", "/api/course-sections/s1/collections/remove", batchRemoveCollectionsRequest{
		CollectionIDs: []string{"u2"},
	}); status != 200 {
		t.Fatalf("remove u2: %d %s", status, body)
	}

	// 删除册次 s1：必须保留卡片库 u1 和卡片 card-keep-1，仅解除挂接
	if status, body, _ := client.request("DELETE", "/api/course-sections/s1", nil); status != 200 {
		t.Fatalf("delete section s1: %d %s", status, body)
	}
	_, rawCols, _ := client.request("GET", "/api/collections", nil)
	var cols []Collection
	_ = json.Unmarshal(rawCols, &cols)
	foundU1 := false
	for _, col := range cols {
		if col.ID == "u1" {
			foundU1 = true
			if col.Deleted || col.CourseSectionID != "" || col.UnitCode != "" || col.SortOrder != 0 {
				t.Fatalf("expected u1 preserved and detached, got %+v", col)
			}
		}
	}
	if !foundU1 {
		t.Fatal("u1 was unexpectedly deleted")
	}
	_, rawCards, _ := client.request("GET", "/api/cards", nil)
	var cards []Card
	_ = json.Unmarshal(rawCards, &cards)
	if len(cards) != 1 || cards[0].ID != card.ID || cards[0].CollectionID != "u1" || cards[0].Deleted {
		t.Fatalf("expected card preserved with original ID and collectionId, got %+v", cards)
	}
}

func TestCourseCatalogSyncRevisionBackupRestoreAndRollback(t *testing.T) {
	_, source, target := accountServer(t)
	registerAccount(t, source, "catalog_sync_src")
	registerAccount(t, target, "catalog_sync_dst")

	getRevision := func(c accountClient) int {
		t.Helper()
		status, body, _ := c.request("GET", "/api/sync-revision", nil)
		var res struct{ Revision int }
		if status != 200 || json.Unmarshal(body, &res) != nil {
			t.Fatalf("get revision: %d %s", status, body)
		}
		return res.Revision
	}

	rev0, otherRev0 := getRevision(source), getRevision(target)
	if status, body, _ := source.request("POST", "/api/courses", Course{ID: "bk-course", Name: "牛津树", SortOrder: 1}); status != 200 {
		t.Fatalf("create course: %d %s", status, body)
	}
	if getRevision(source) != rev0+1 || getRevision(target) != otherRev0 {
		t.Fatal("course write did not advance sync-revision exclusively for owner")
	}
	if status, body, _ := source.request("POST", "/api/course-sections", CourseSection{ID: "bk-sec", CourseID: "bk-course", Name: "Level 1", SortOrder: 1}); status != 200 {
		t.Fatalf("create section: %d %s", status, body)
	}
	if getRevision(source) != rev0+2 {
		t.Fatal("section write did not advance sync-revision")
	}
	if status, body, _ := source.request("POST", "/api/collections", Collection{ID: "bk-col", Name: "Lesson 1", CourseSectionID: "bk-sec", UnitCode: "L1", SortOrder: 1}); status != 200 {
		t.Fatalf("create collection: %d %s", status, body)
	}
	if status, body, _ := source.request("POST", "/api/cards", Card{ID: "bk-card", CollectionID: "bk-col", Word: "orange", Meaning: "橙子", Type: "word"}); status != 201 {
		t.Fatalf("create card: %d %s", status, body)
	}

	// 失败回滚测试：备份中 section 引用了不存在的 courseId，恢复必须返回 400 且不残留任何记录
	brokenBackup := map[string]any{
		"version": 1,
		"courses": []Course{{ID: "rollback-course", Name: "应回滚的教材", SortOrder: 1}},
		"courseSections": []CourseSection{
			{ID: "broken-sec", CourseID: "missing-course", Name: "无效册次", SortOrder: 1},
		},
		"collections": []Collection{{ID: "rollback-col", Name: "应回滚的集合"}},
	}
	if status, _, _ := target.request("POST", "/api/restore", brokenBackup); status != 400 {
		t.Fatalf("expected 400 for broken backup restore, got %d", status)
	}
	_, targetCoursesRaw, _ := target.request("GET", "/api/courses", nil)
	var targetCourses []Course
	_ = json.Unmarshal(targetCoursesRaw, &targetCourses)
	if len(targetCourses) != 0 {
		t.Fatalf("expected rollback leaving 0 courses in target, got %+v", targetCourses)
	}

	// 正常备份与恢复
	status, exported, _ := source.request("GET", "/api/backup", nil)
	if status != 200 {
		t.Fatalf("export backup: %d %s", status, exported)
	}
	if status, body, _ := target.request("POST", "/api/restore", json.RawMessage(exported)); status != 200 {
		t.Fatalf("restore backup: %d %s", status, body)
	}
	status, catalogRaw, _ := target.request("GET", "/api/course-catalog", nil)
	if status != 200 {
		t.Fatalf("get restored catalog: %d %s", status, catalogRaw)
	}
	var restored courseCatalogResponse
	if err := json.Unmarshal(catalogRaw, &restored); err != nil {
		t.Fatalf("unmarshal restored catalog: %v", err)
	}
	if len(restored.Courses) != 1 || restored.Courses[0].ID != "bk-course" ||
		len(restored.Courses[0].Sections) != 1 || restored.Courses[0].Sections[0].ID != "bk-sec" ||
		len(restored.Courses[0].Sections[0].Collections) != 1 || restored.Courses[0].Sections[0].Collections[0].ID != "bk-col" ||
		restored.Courses[0].Sections[0].Collections[0].UnitCode != "L1" {
		t.Fatalf("unexpected restored catalog: %+v", restored)
	}
}
