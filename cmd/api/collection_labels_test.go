package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPersonalCollectionLabelsNormalizeDedupeAndBounds(t *testing.T) {
	_, user, _ := accountServer(t)
	registerAccount(t, user, "label_owner")

	// 无标签卡片库正常工作
	if status, body, _ := user.request("POST", "/api/collections", map[string]any{
		"id":          "untagged",
		"name":        "无标签集合",
		"description": "",
		"archived":    false,
	}); status != 200 {
		t.Fatalf("save untagged collection failed: %d %s", status, body)
	}

	// 归一化、折叠空白、大小写不敏感去重并保留首次出现顺序
	status, body, _ := user.request("POST", "/api/collections", map[string]any{
		"id":          "tagged",
		"name":        "三年级上册",
		"description": "课内词汇",
		"archived":    false,
		"labels":      []string{"  三年级 ", "Unit   1", "unit 1", "   ", "绘本阅读", "三年级"},
	})
	if status != 200 {
		t.Fatalf("save tagged collection failed: %d %s", status, body)
	}
	var saved Collection
	if err := json.Unmarshal(body, &saved); err != nil {
		t.Fatalf("decode saved collection: %v", err)
	}
	want := []string{"三年级", "Unit 1", "绘本阅读"}
	if strings.Join(saved.Labels, "|") != strings.Join(want, "|") {
		t.Fatalf("got labels %v, want %v", saved.Labels, want)
	}

	// 单标签超过 24 字拒绝
	tooLong := strings.Repeat("词", 25)
	if status, _, _ := user.request("POST", "/api/collections", map[string]any{
		"id":     "too-long",
		"name":   "超长标签",
		"labels": []string{tooLong},
	}); status != 400 {
		t.Fatalf("expected 400 for overlong label, got %d", status)
	}

	// 超过 8 个去重后标签拒绝
	nineLabels := []string{"L1", "L2", "L3", "L4", "L5", "L6", "L7", "L8", "L9"}
	if status, _, _ := user.request("POST", "/api/collections", map[string]any{
		"id":     "too-many",
		"name":   "过多标签",
		"labels": nineLabels,
	}); status != 400 {
		t.Fatalf("expected 400 for too many labels, got %d", status)
	}
}

func TestPersonalCollectionLabelsPreserveOnAbsentAndExplicitClear(t *testing.T) {
	_, user, _ := accountServer(t)
	registerAccount(t, user, "label_compat")

	if status, body, _ := user.request("POST", "/api/collections", map[string]any{
		"id":          "col-1",
		"name":        "原始名称",
		"description": "说明",
		"archived":    false,
		"labels":      []string{"三年级", "绘本"},
	}); status != 200 {
		t.Fatalf("create collection failed: %d %s", status, body)
	}

	// 模拟旧客户端保存：payload 中不含 labels 字段，应保留已有标签
	status, body, _ := user.request("POST", "/api/collections", map[string]any{
		"id":          "col-1",
		"name":        "更新后的名称",
		"description": "说明",
		"archived":    false,
	})
	if status != 200 {
		t.Fatalf("legacy save failed: %d %s", status, body)
	}
	var afterLegacy Collection
	if err := json.Unmarshal(body, &afterLegacy); err != nil {
		t.Fatalf("decode after legacy save: %v", err)
	}
	if strings.Join(afterLegacy.Labels, "|") != "三年级|绘本" {
		t.Fatalf("expected legacy save to preserve labels, got %v", afterLegacy.Labels)
	}

	// 显式传入空数组 [] 应清空标签
	status, body, _ = user.request("POST", "/api/collections", map[string]any{
		"id":          "col-1",
		"name":        "更新后的名称",
		"description": "说明",
		"archived":    false,
		"labels":      []string{},
	})
	if status != 200 {
		t.Fatalf("explicit clear failed: %d %s", status, body)
	}
	var afterClear Collection
	if err := json.Unmarshal(body, &afterClear); err != nil {
		t.Fatalf("decode after clear: %v", err)
	}
	if len(afterClear.Labels) != 0 {
		t.Fatalf("expected explicit clear to empty labels, got %v", afterClear.Labels)
	}

	// 清空后再次用旧客户端保存，不应复活旧标签
	status, body, _ = user.request("POST", "/api/collections", map[string]any{
		"id":          "col-1",
		"name":        "再次更新",
		"description": "说明",
		"archived":    false,
	})
	if status != 200 {
		t.Fatalf("second legacy save failed: %d %s", status, body)
	}
	var afterSecond Collection
	if err := json.Unmarshal(body, &afterSecond); err != nil {
		t.Fatalf("decode after second save: %v", err)
	}
	if len(afterSecond.Labels) != 0 {
		t.Fatalf("cleared labels should stay empty, got %v", afterSecond.Labels)
	}
}

func TestPersonalCollectionLabelsBackupAndRestoreRoundTrip(t *testing.T) {
	_, source, target := accountServer(t)
	registerAccount(t, source, "label_backup_src")
	registerAccount(t, target, "label_backup_dst")

	if status, body, _ := source.request("POST", "/api/collections", Collection{
		ID:     "col-labeled",
		Name:   "精读绘本",
		Labels: []string{"绘本", "高频词"},
	}); status != 200 {
		t.Fatalf("save labeled collection: %d %s", status, body)
	}
	if status, body, _ := source.request("POST", "/api/collections", Collection{
		ID:   "col-plain",
		Name: "普通词本",
	}); status != 200 {
		t.Fatalf("save plain collection: %d %s", status, body)
	}

	status, exported, _ := source.request("GET", "/api/backup", nil)
	if status != 200 {
		t.Fatalf("export backup failed: %d %s", status, exported)
	}
	if status, body, _ := target.request("POST", "/api/restore", json.RawMessage(exported)); status != 200 {
		t.Fatalf("restore backup failed: %d %s", status, body)
	}

	// 兼容旧格式 JSON 备份（不含 labels 字段）
	legacyPayload := map[string]any{
		"version": 1,
		"collections": []map[string]any{
			{"id": "col-legacy-backup", "name": "旧备份卡片库", "description": "", "archived": false},
		},
	}
	if status, body, _ := target.request("POST", "/api/restore", legacyPayload); status != 200 {
		t.Fatalf("restore legacy backup failed: %d %s", status, body)
	}

	// 非法标签的备份应被拒绝
	invalidPayload := map[string]any{
		"version": 1,
		"collections": []map[string]any{
			{"id": "col-bad-backup", "name": "非法标签", "labels": []string{strings.Repeat("x", 25)}},
		},
	}
	if status, _, _ := target.request("POST", "/api/restore", invalidPayload); status != 400 {
		t.Fatalf("expected 400 for invalid backup labels, got %d", status)
	}

	status, rawCols, _ := target.request("GET", "/api/collections", nil)
	if status != 200 {
		t.Fatalf("list restored collections: %d %s", status, rawCols)
	}
	var cols []Collection
	if err := json.Unmarshal(rawCols, &cols); err != nil {
		t.Fatalf("decode restored collections: %v", err)
	}
	byID := map[string]Collection{}
	for _, col := range cols {
		byID[col.ID] = col
	}
	if got := strings.Join(byID["col-labeled"].Labels, "|"); got != "绘本|高频词" {
		t.Fatalf("restored labels mismatch: got %q", got)
	}
	if len(byID["col-plain"].Labels) != 0 {
		t.Fatalf("plain collection should stay untagged, got %v", byID["col-plain"].Labels)
	}
	if byID["col-legacy-backup"].Name != "旧备份卡片库" || len(byID["col-legacy-backup"].Labels) != 0 {
		t.Fatalf("legacy backup collection mismatch: %+v", byID["col-legacy-backup"])
	}
}

func TestPublicCollectionLabelsStayInAdminAndCopyStartsClean(t *testing.T) {
	s, admin, user := accountServer(t)
	loginPlatformAdmin(t, s, admin, "label_public_admin")
	registerAccount(t, user, "copy_clean_user")

	status, body, _ := admin.request("POST", "/api/admin/public/collections", map[string]any{
		"id":          "pub-clean",
		"name":        "公共绘本",
		"description": "公开词表",
		"published":   true,
		"archived":    false,
		"labels":      []string{"  后台标签 ", "后台标签"},
	})
	if status != 200 {
		t.Fatalf("create public collection failed: %d %s", status, body)
	}
	var pub Collection
	if err := json.Unmarshal(body, &pub); err != nil {
		t.Fatalf("decode public collection: %v", err)
	}
	if strings.Join(pub.Labels, "|") != "后台标签" {
		t.Fatalf("expected normalized admin labels, got %v", pub.Labels)
	}
	status, body, _ = admin.request("GET", "/api/admin/public/collections?withCount=1", nil)
	if status != 200 || !strings.Contains(string(body), "后台标签") {
		t.Fatalf("admin list should include labels: %d %s", status, body)
	}
	for _, path := range []string{"/api/public/collections", "/api/public/collections/pub-clean"} {
		status, body, _ := user.request("GET", path, nil)
		if status != 200 || strings.Contains(string(body), "后台标签") {
			t.Fatalf("family response should omit admin labels for %s: %d %s", path, status, body)
		}
	}

	status, copyBody, _ := user.request("POST", "/api/public/collections/pub-clean/copy", map[string]any{
		"requestId": "copy-req-clean-1234",
	})
	if status != 201 {
		t.Fatalf("copy public collection failed: %d %s", status, copyBody)
	}
	var copied struct {
		Collection Collection `json:"collection"`
	}
	if err := json.Unmarshal(copyBody, &copied); err != nil {
		t.Fatalf("decode copy response: %v", err)
	}
	if len(copied.Collection.Labels) != 0 {
		t.Fatalf("copied collection should start without labels, got %v", copied.Collection.Labels)
	}
}

func TestAdminBatchAddsCollectionLabelsAtomically(t *testing.T) {
	s, admin, family := accountServer(t)
	loginPlatformAdmin(t, s, admin, "label_batch_admin")
	registerAccount(t, family, "label_batch_family")

	first := Collection{ID: "label-first", Name: "第一课", Published: true, Labels: []string{"原标签"}}
	second := Collection{ID: "label-second", Name: "第二课", Labels: []string{"a", "b", "c", "d", "e", "f", "g", "h"}}
	for _, collection := range []Collection{first, second} {
		if status, body, _ := admin.request("POST", "/api/admin/public/collections", collection); status != 200 {
			t.Fatalf("create collection %s: %d %s", collection.ID, status, body)
		}
	}
	payload := map[string]any{"collectionIds": []string{first.ID, second.ID}, "labels": []string{"共同标签"}}
	const path = "/api/admin/public/collections/labels"
	if status, _, _ := family.request("POST", path, payload); status != 403 {
		t.Fatalf("family account must not manage public labels, got %d", status)
	}
	if status, body, _ := admin.request("POST", path, payload); status != 400 {
		t.Fatalf("expected label limit error: %d %s", status, body)
	}
	pub := s.scope("@public")
	var stored Collection
	if err := pub.get("collections", first.ID, &stored); err != nil || strings.Join(stored.Labels, "|") != "原标签" {
		t.Fatalf("failed batch partially updated collection: %+v, %v", stored, err)
	}

	// The normal edit endpoint accepts explicit clearing, including for drafts.
	if status, body, _ := admin.request("POST", "/api/admin/public/collections", map[string]any{
		"id": second.ID, "name": second.Name, "labels": []string{},
	}); status != 200 {
		t.Fatalf("clear existing labels: %d %s", status, body)
	}
	for range 2 {
		if status, body, _ := admin.request("POST", path, payload); status != 200 {
			t.Fatalf("append public labels: %d %s", status, body)
		}
	}
	for id, expected := range map[string]string{first.ID: "原标签|共同标签", second.ID: "共同标签"} {
		var got Collection
		if err := pub.get("collections", id, &got); err != nil || strings.Join(got.Labels, "|") != expected || got.Published != (id == first.ID) {
			t.Fatalf("unexpected collection after batch: %+v, %v", got, err)
		}
	}
	var updates int
	err := s.QueryRow("SELECT count(*) FROM audit_logs WHERE module='collections' AND action='update' AND target_id=?", first.ID).Scan(&updates)
	if err != nil || updates != 1 {
		t.Fatalf("expected one successful update in audit log, got %d, %v", updates, err)
	}
}
