package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

func TestPublicCatalogVisibilityAndAddSection(t *testing.T) {
	s, family, _ := accountServer(t)
	registerAccount(t, family, "family_reader")

	// 初始化平台管理员会话用于准备 @public 公共教材数据
	jar, _ := cookiejar.New(nil)
	admin := accountClient{client: &http.Client{Jar: jar}, base: family.base, t: t, auth: family.auth, mail: family.mail}
	loginPlatformAdmin(t, s, admin, "catalog_admin")

	// 准备家庭已有卡片库和卡片，验证按册添加后原有 ID 不受影响
	if status, body, _ := family.request("POST", "/api/collections", Collection{ID: "family-existing-col", Name: "家庭自建卡片库"}); status != 200 {
		t.Fatalf("create family collection: %d %s", status, body)
	}
	existingCard := seedCards[0]
	existingCard.ID, existingCard.CollectionID = "family-existing-card", "family-existing-col"
	if status, body, _ := family.request("POST", "/api/cards", existingCard); status != 200 && status != 201 {
		t.Fatalf("create family card: %d %s", status, body)
	}

	// 1. 在 @public 创建已发布教材、上下两册，以及草稿/已删除内容用于验证可见性过滤
	pubCourse := Course{ID: "pub-pep", Name: "人教 PEP", Publisher: "人教社", Stage: "小学", SortOrder: 1}
	if status, body, _ := admin.request("POST", "/api/admin/public/courses", pubCourse); status != 200 {
		t.Fatalf("create pub course: %d %s", status, body)
	}
	deletedCourse := Course{ID: "pub-deleted-course", Name: "已删除教材", SortOrder: 2}
	if status, body, _ := admin.request("POST", "/api/admin/public/courses", deletedCourse); status != 200 {
		t.Fatalf("create deleted course: %d %s", status, body)
	}
	deletedCourse.Deleted = true
	if status, body, _ := admin.request("POST", "/api/admin/public/courses", deletedCourse); status != 200 {
		t.Fatalf("mark deleted course: %d %s", status, body)
	}

	sec3A := CourseSection{ID: "pub-pep-3a", CourseID: pubCourse.ID, Name: "三年级上册", Code: "3A", SortOrder: 1}
	sec3B := CourseSection{ID: "pub-pep-3b", CourseID: pubCourse.ID, Name: "三年级下册", Code: "3B", SortOrder: 2}
	secEmpty := CourseSection{ID: "pub-pep-empty", CourseID: pubCourse.ID, Name: "无已发布单元册次", Code: "3E", SortOrder: 3}
	for _, sec := range []CourseSection{sec3A, sec3B, secEmpty} {
		if status, body, _ := admin.request("POST", "/api/admin/public/course-sections", sec); status != 200 {
			t.Fatalf("create pub section %s: %d %s", sec.ID, status, body)
		}
	}

	// sec3A 下创建：1 个已发布单元 + 1 个草稿单元 + 1 个已删除单元
	u1Pub := Collection{ID: "pub-3a-u1", Name: "Unit 1", CourseSectionID: sec3A.ID, UnitCode: "U1", SortOrder: 1, Published: true, Labels: []string{"后台专用标签"}}
	u2Draft := Collection{ID: "pub-3a-u2-draft", Name: "Unit 2 草稿", CourseSectionID: sec3A.ID, UnitCode: "U2", SortOrder: 2, Published: false}
	u3Deleted := Collection{ID: "pub-3a-u3-del", Name: "Unit 3 已删", CourseSectionID: sec3A.ID, UnitCode: "U3", SortOrder: 3, Published: true}
	// sec3B 下创建：1 个已发布单元（同名 Unit 1）
	u3b1Pub := Collection{ID: "pub-3b-u1", Name: "Unit 1", CourseSectionID: sec3B.ID, UnitCode: "U1", SortOrder: 1, Published: true}
	// secEmpty 下仅放草稿单元
	uEmptyDraft := Collection{ID: "pub-empty-draft", Name: "Draft Only", CourseSectionID: secEmpty.ID, UnitCode: "U1", SortOrder: 1, Published: false}

	for _, col := range []Collection{u1Pub, u2Draft, u3Deleted, u3b1Pub, uEmptyDraft} {
		if status, body, _ := admin.request("POST", "/api/admin/public/collections", col); status != 200 {
			t.Fatalf("create pub collection %s: %d %s", col.ID, status, body)
		}
	}
	u3Deleted.Deleted = true
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", u3Deleted); status != 200 {
		t.Fatalf("delete pub collection: %d %s", status, body)
	}

	// 为 u1Pub 添加 2 张有效卡片 + 1 张已删除卡片；为 u3b1Pub 添加 1 张有效卡片
	c1 := seedCards[0]
	c1.ID, c1.CollectionID = "pub-card-1", u1Pub.ID
	c2 := seedCards[1]
	c2.ID, c2.CollectionID = "pub-card-2", u1Pub.ID
	cDel := seedCards[2]
	cDel.ID, cDel.CollectionID, cDel.Deleted = "pub-card-del", u1Pub.ID, true
	c3b := seedCards[3]
	c3b.ID, c3b.CollectionID = "pub-card-3b", u3b1Pub.ID
	for _, card := range []Card{c1, c2, cDel, c3b} {
		if status, body, _ := admin.request("POST", "/api/admin/public/cards", card); status != 200 && status != 201 {
			t.Fatalf("create pub card %s: %d %s", card.ID, status, body)
		}
	}

	// 2. 家庭用户浏览公共教材目录：只看到非删除教材、有已发布单元的册次、且仅含 published=true 且未删除的单元
	status, rawCatalog, _ := family.request("GET", "/api/public/catalog", nil)
	if status != 200 {
		t.Fatalf("get public catalog: %d %s", status, rawCatalog)
	}
	var catalog publicCatalogResponse
	if err := json.Unmarshal(rawCatalog, &catalog); err != nil {
		t.Fatalf("unmarshal public catalog: %v", err)
	}
	if len(catalog.Courses) != 1 || catalog.Courses[0].ID != pubCourse.ID {
		t.Fatalf("expected only 1 active public course, got %+v", catalog.Courses)
	}
	if len(catalog.Courses[0].Sections) != 2 {
		t.Fatalf("expected 2 sections with published units (secEmpty excluded), got %+v", catalog.Courses[0].Sections)
	}
	got3A := catalog.Courses[0].Sections[0]
	if got3A.ID != sec3A.ID || got3A.UnitCount != 1 || got3A.CardCount != 2 || got3A.Added {
		t.Fatalf("unexpected 3A section summary: %+v", got3A)
	}
	if len(got3A.Collections) != 1 || got3A.Collections[0].ID != u1Pub.ID || got3A.Collections[0].CardCount != 2 || len(got3A.Collections[0].Labels) != 0 {
		t.Fatalf("expected only published non-deleted unit in 3A, got %+v", got3A.Collections)
	}

	// 尝试添加无已发布单元的空册次应返回 404
	if status, _, _ := family.request("POST", "/api/public/sections/"+secEmpty.ID+"/add", map[string]string{}); status != 404 {
		t.Fatalf("expected 404 for section without published units, got %d", status)
	}

	// 3. 按册一键添加三年级上册
	status, rawAdd1, _ := family.request("POST", "/api/public/sections/"+sec3A.ID+"/add", map[string]string{"requestId": "add-pep-3a-first"})
	if status != 200 {
		t.Fatalf("add section 3A: %d %s", status, rawAdd1)
	}
	var add1 addPublicSectionResponse
	if err := json.Unmarshal(rawAdd1, &add1); err != nil {
		t.Fatalf("unmarshal add1: %v", err)
	}
	if add1.AlreadyAdded || add1.CopiedUnits != 1 || add1.CopiedCards != 2 {
		t.Fatalf("unexpected add1 result: %+v", add1)
	}
	if add1.Course.SourceID != pubCourse.ID || add1.Section.SourceID != sec3A.ID || add1.Collections[0].SourceID != u1Pub.ID {
		t.Fatalf("expected sourceId recorded on course/section/collection, got %+v", add1)
	}
	if add1.Collections[0].Published || len(add1.Collections[0].Labels) != 0 {
		t.Fatalf("copied family collection should start as an untagged draft, got %+v", add1.Collections[0])
	}

	// 4. 重复添加同一公共册次（使用不同的 requestId）：应识别已有映射且不重复拷贝
	status, rawAdd2, _ := family.request("POST", "/api/public/sections/"+sec3A.ID+"/add", map[string]string{"requestId": "add-pep-3a-second"})
	if status != 200 {
		t.Fatalf("re-add section 3A: %d %s", status, rawAdd2)
	}
	var add2 addPublicSectionResponse
	if err := json.Unmarshal(rawAdd2, &add2); err != nil {
		t.Fatalf("unmarshal add2: %v", err)
	}
	if !add2.AlreadyAdded || add2.CopiedUnits != 0 || add2.CopiedCards != 0 {
		t.Fatalf("expected duplicate add recognized without copying, got %+v", add2)
	}
	if add2.Course.ID != add1.Course.ID || add2.Section.ID != add1.Section.ID || len(add2.Collections) != 1 || add2.Collections[0].ID != add1.Collections[0].ID {
		t.Fatalf("expected existing local mapping returned, got add1=%+v add2=%+v", add1, add2)
	}

	// 5. 添加同一教材的三年级下册：应复用本地已有教材 Course（同 ID），新建册次与单元
	status, rawAdd3B, _ := family.request("POST", "/api/public/sections/"+sec3B.ID+"/add", map[string]string{})
	if status != 200 {
		t.Fatalf("add section 3B: %d %s", status, rawAdd3B)
	}
	var add3B addPublicSectionResponse
	_ = json.Unmarshal(rawAdd3B, &add3B)
	if add3B.AlreadyAdded || add3B.Course.ID != add1.Course.ID || add3B.Section.ID == add1.Section.ID || add3B.CopiedUnits != 1 || add3B.CopiedCards != 1 {
		t.Fatalf("expected 3B to reuse local course and create new section/unit, got %+v", add3B)
	}

	// 6. 验证家庭原有卡片库和卡片 ID 完好无损，且公共目录已标记 added=true
	_, rawFamCols, _ := family.request("GET", "/api/collections", nil)
	var famCols []Collection
	_ = json.Unmarshal(rawFamCols, &famCols)
	if len(famCols) != 3 { // 1 原有 + 3A Unit1 + 3B Unit1
		t.Fatalf("expected 3 family collections, got %d: %+v", len(famCols), famCols)
	}
	_, rawFamCards, _ := family.request("GET", "/api/cards", nil)
	var famCards []Card
	_ = json.Unmarshal(rawFamCards, &famCards)
	if len(famCards) != 4 { // 1 原有 + 2(3A) + 1(3B)
		t.Fatalf("expected 4 family cards, got %d", len(famCards))
	}
	foundOriginalCard := false
	for _, c := range famCards {
		if c.ID == "family-existing-card" && c.CollectionID == "family-existing-col" {
			foundOriginalCard = true
		}
	}
	if !foundOriginalCard {
		t.Fatalf("expected existing family card ID preserved")
	}

	_, rawCatalogAfter, _ := family.request("GET", "/api/public/catalog", nil)
	var catalogAfter publicCatalogResponse
	_ = json.Unmarshal(rawCatalogAfter, &catalogAfter)
	if !catalogAfter.Courses[0].Sections[0].Added || catalogAfter.Courses[0].Sections[0].LocalSectionID != add1.Section.ID || catalogAfter.Courses[0].Sections[0].NewUnitCount != 0 {
		t.Fatalf("expected public catalog to mark 3A as added with 0 new units, got %+v", catalogAfter.Courses[0].Sections[0])
	}

	// 7. 管理员在已添加的 3A 册次中新增一个已发布单元及卡片，家庭再次同步应只增量复制该新单元
	u2New := Collection{ID: "pub-3a-u2", Name: "Unit 2", CourseSectionID: sec3A.ID, UnitCode: "U2", SortOrder: 2, Published: true}
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", u2New); status != 200 {
		t.Fatalf("create u2New: %d %s", status, body)
	}
	if status, body, _ := admin.request("POST", "/api/admin/public/cards", Card{
		ID: "pub-3a-u2-c1", Type: "word", Word: "cat", Meaning: "猫", CollectionID: u2New.ID,
	}); status != 200 && status != 201 {
		t.Fatalf("create u2New card: %d %s", status, body)
	}

	_, rawCatalogUpdated, _ := family.request("GET", "/api/public/catalog", nil)
	var catalogUpdated publicCatalogResponse
	_ = json.Unmarshal(rawCatalogUpdated, &catalogUpdated)
	if catalogUpdated.Courses[0].Sections[0].NewUnitCount != 1 {
		t.Fatalf("expected newUnitCount=1 for 3A, got %+v", catalogUpdated.Courses[0].Sections[0])
	}

	status, rawSync, _ := family.request("POST", "/api/public/sections/"+sec3A.ID+"/add", map[string]string{"requestId": "sync-pep-3a-new-unit"})
	if status != 200 {
		t.Fatalf("sync section 3A: %d %s", status, rawSync)
	}
	var syncResp addPublicSectionResponse
	_ = json.Unmarshal(rawSync, &syncResp)
	if !syncResp.AlreadyAdded || syncResp.CopiedUnits != 1 || syncResp.CopiedCards != 1 || len(syncResp.Collections) != 2 {
		t.Fatalf("expected incremental sync of 1 unit and 1 card, got %+v", syncResp)
	}
	if syncResp.Collections[0].ID != add1.Collections[0].ID || syncResp.Collections[1].SourceID != u2New.ID {
		t.Fatalf("expected existing unit preserved and new unit appended, got %+v", syncResp.Collections)
	}
}

func TestPublicVolumeDraftPublishAndWithdraw(t *testing.T) {
	s, family, admin := accountServer(t)
	registerAccount(t, family, "draft_reader")
	loginPlatformAdmin(t, s, admin, "draft_admin")

	request := func(client accountClient, method, path string, input, result any, want int) {
		t.Helper()
		status, body, _ := client.request(method, "/api"+path, input)
		if status != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, status, want, body)
		}
		if result != nil {
			if err := json.Unmarshal(body, result); err != nil {
				t.Fatal(err)
			}
		}
	}

	course := Course{ID: "textbook", Name: "样本教材"}
	section := CourseSection{ID: "volume", CourseID: course.ID, Name: "样本上册", Published: new(bool)}
	request(admin, "POST", "/admin/public/courses", course, nil, 200)
	for _, col := range []Collection{
		{ID: "unit-a", Name: "单元甲", Published: true},
		{ID: "unit-b", Name: "单元乙", Published: true},
		{ID: "draft-unit", Name: "单元草稿"},
		{ID: "standalone", Name: "独立卡片库", Published: true},
	} {
		request(admin, "POST", "/admin/public/collections", col, nil, 200)
	}
	request(admin, "POST", "/admin/public/course-sections", section, nil, 200)
	addPath := "/public/sections/volume/add"

	var catalog publicCatalogResponse
	checkHidden := func() {
		t.Helper()
		request(family, "GET", "/public/catalog", nil, &catalog, 200)
		if len(catalog.Courses) != 0 {
			t.Fatalf("draft volume appeared in the public catalog: %+v", catalog.Courses)
		}
		request(family, "POST", addPath, map[string]string{}, nil, 404)
	}
	published := true
	section.Published = &published
	request(admin, "POST", "/admin/public/course-sections", section, nil, 400)
	request(admin, "POST", "/admin/public/course-sections/volume/collections", batchAssignCollectionsRequest{
		Replace: true,
		Items: []sectionCollectionItem{
			{CollectionID: "unit-a", SortOrder: 1, UnitCode: "U2"},
			{CollectionID: "draft-unit", SortOrder: 2},
			{CollectionID: "unit-b", SortOrder: 0, UnitCode: "U1"},
		},
	}, nil, 200)
	checkHidden()
	// A metadata-only write from an older client must preserve an explicit draft.
	section.Published = nil
	section.Name = "样本第一册"
	request(admin, "POST", "/admin/public/course-sections", section, nil, 200)
	checkHidden()
	request(family, "GET", "/public/collections/standalone", nil, nil, 200)
	request(family, "GET", "/public/collections/draft-unit", nil, nil, 404)
	var publishedCollection struct{ Collection Collection }
	request(family, "GET", "/public/collections/unit-a", nil, &publishedCollection, 200)
	if publishedCollection.Collection.CourseSectionID != "" || publishedCollection.Collection.UnitCode != "" || publishedCollection.Collection.SortOrder != 0 {
		t.Fatalf("published standalone preview exposed draft volume placement: %+v", publishedCollection.Collection)
	}

	section.Published = &published
	request(admin, "POST", "/admin/public/course-sections", section, nil, 200)
	request(family, "GET", "/public/catalog", nil, &catalog, 200)
	if len(catalog.Courses) != 1 || len(catalog.Courses[0].Sections) != 1 {
		t.Fatalf("expected the published volume: %+v", catalog)
	}
	volume := catalog.Courses[0].Sections[0]
	if volume.Added || len(volume.Collections) != 2 || volume.Collections[0].ID != "unit-b" || volume.Collections[1].ID != "unit-a" {
		t.Fatalf("expected only published units in the configured order: %+v", volume)
	}
	var standaloneCopy struct{ Collection Collection }
	request(family, "POST", "/public/collections/unit-b/copy", map[string]string{"requestId": "standalone-copy"}, &standaloneCopy, 201)
	var replay struct{ Collection Collection }
	request(family, "POST", "/public/collections/unit-b/copy", map[string]string{"requestId": "standalone-copy"}, &replay, 200)
	if replay.Collection.ID != standaloneCopy.Collection.ID {
		t.Fatal("retry returned a different copy")
	}
	request(family, "POST", "/public/collections/unit-a/copy", map[string]string{"requestId": "standalone-copy"}, nil, 409)
	request(family, "POST", addPath, map[string]string{"requestId": "standalone-copy"}, nil, 409)
	if standaloneCopy.Collection.CourseSectionID != "" || standaloneCopy.Collection.UnitCode != "" {
		t.Fatalf("standalone copy retained public directory placement: %+v", standaloneCopy.Collection)
	}
	var added addPublicSectionResponse
	request(family, "POST", addPath, map[string]string{"requestId": "section-receipt"}, &added, 200)
	request(family, "POST", "/public/collections/unit-b/copy", map[string]string{"requestId": "section-receipt"}, nil, 409)
	var replaySection addPublicSectionResponse
	request(family, "POST", addPath, map[string]string{"requestId": "section-receipt"}, &replaySection, 200)
	if replaySection.Section.ID != added.Section.ID || replaySection.AlreadyAdded != added.AlreadyAdded {
		t.Fatal("section retry returned a different receipt")
	}
	if added.AlreadyAdded || added.Section.Published != nil || len(added.Collections) != 2 || added.Collections[0].SourceID != "unit-b" {
		t.Fatalf("unexpected local volume: %+v", added)
	}

	published = false
	request(admin, "POST", "/admin/public/course-sections", section, nil, 200)
	checkHidden()
	var local courseCatalogResponse
	request(family, "GET", "/course-catalog", nil, &local, 200)
	if len(local.Courses) != 1 || len(local.Courses[0].Sections) != 1 || local.Courses[0].Sections[0].ID != added.Section.ID {
		t.Fatalf("withdrawal affected the local volume: %+v", local)
	}
	published = true
	request(admin, "POST", "/admin/public/course-sections", section, nil, 200)
	request(family, "GET", "/public/catalog", nil, &catalog, 200)
	if len(catalog.Courses) != 1 || !catalog.Courses[0].Sections[0].Added {
		t.Fatalf("republished volume lost the added state: %+v", catalog)
	}
}
