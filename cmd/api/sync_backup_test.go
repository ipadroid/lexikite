package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestPersonalRevisionTracksWritesWithoutAffectingOtherAccounts(t *testing.T) {
	_, a, b := accountServer(t)
	registerAccount(t, a, "revision_one")
	registerAccount(t, b, "revision_two")
	getRevision := func(c accountClient) int {
		t.Helper()
		status, body, _ := c.request("GET", "/api/sync-revision", nil)
		var result struct{ Revision int }
		if status != 200 || json.Unmarshal(body, &result) != nil {
			t.Fatalf("read revision: %d %s", status, body)
		}
		return result.Revision
	}
	start, other := getRevision(a), getRevision(b)
	group := Collection{ID: "revision-set", Name: "Set"}
	write := func() {
		t.Helper()
		if status, body, _ := a.request("POST", "/api/collections", group); status != 200 {
			t.Fatalf("write collection: %d %s", status, body)
		}
	}
	write()
	if getRevision(a) != start+1 || getRevision(b) != other {
		t.Fatal("revision did not isolate the changed account")
	}
	write()
	if getRevision(a) != start+1 {
		t.Fatal("unchanged value advanced revision")
	}
	group.Deleted = true
	write()
	if getRevision(a) != start+2 {
		t.Fatal("tombstone did not advance revision")
	}
}

func TestLargeAccountBackupRoundTripPreservesHistoricalResult(t *testing.T) {
	s, source, target := accountServer(t)
	sourceUser := registerAccount(t, source, "backup_source")
	targetUser := registerAccount(t, target, "backup_target")
	sourceLearnerID := restoreSafetyLearnerID(t, s, sourceUser.ID)
	targetLearnerID := restoreSafetyLearnerID(t, s, targetUser.ID)
	c := Card{ID: "edited-card", Word: "apple", Meaning: "苹果", Type: "word"}
	if status, body, _ := source.request("POST", "/api/cards", c); status != 201 {
		t.Fatalf("save card: %d %s", status, body)
	}
	a := Attempt{ID: "historical", CardID: c.ID, Mode: "word-order", Answer: "apple", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if status, body, _ := source.request("POST", "/api/attempts", a); status != 200 {
		t.Fatalf("save attempt: %d %s", status, body)
	}
	c.Word, c.Type = "I like pears.", "sentence"
	if status, body, _ := source.request("POST", "/api/cards", c); status != 201 {
		t.Fatalf("edit card: %d %s", status, body)
	}
	attempts := make([]Attempt, 21000)
	for i := range attempts {
		attempts[i] = Attempt{ID: fmt.Sprintf("a-%05d", i), CardID: c.ID, Mode: "translate",
			Answer: c.Word, Result: "correct", RuleVersion: 1, CreatedAt: a.CreatedAt}
	}
	// 旧格式备份的 attempts 无 learnerId 归属，恢复时必须显式指定 legacyLearnerId。
	importMany := map[string]any{"version": 1, "legacyLearnerId": sourceLearnerID, "attempts": attempts}
	data, _ := json.Marshal(importMany)
	if len(data) <= 4<<20 {
		t.Fatal("fixture must exceed the old request limit")
	}
	if status, body, _ := source.request("POST", "/api/restore", importMany); status != 200 {
		t.Fatalf("seed large data: %d %s", status, body)
	}
	status, exported, _ := source.request("GET", "/api/backup", nil)
	if status != 200 || len(exported) <= 4<<20 {
		t.Fatalf("large export failed: %d, size %d", status, len(exported))
	}
	// 导出的 v1 attempts 携带源家庭 learnerId，跨家庭直接恢复会被拒绝（防静默混叠）；
	// 按旧格式空归属处理：清空 learnerId 并以 legacyLearnerId 显式归入目标家庭档案后再恢复。
	var exportedMap map[string]any
	if err := json.Unmarshal(exported, &exportedMap); err != nil {
		t.Fatalf("decode exported backup: %v", err)
	}
	if rawAttempts, ok := exportedMap["attempts"].([]any); ok {
		for _, item := range rawAttempts {
			if record, ok := item.(map[string]any); ok {
				delete(record, "learnerId")
			}
		}
	}
	exportedMap["legacyLearnerId"] = targetLearnerID
	transformed, _ := json.Marshal(exportedMap)
	if status, body, _ := target.request("POST", "/api/restore", json.RawMessage(transformed)); status != 200 {
		t.Fatalf("restore: %d %s", status, body)
	}
	_, rows, _ := target.request("GET", "/api/attempts", nil)
	var restored []Attempt
	if err := json.Unmarshal(rows, &restored); err != nil || len(restored) != len(attempts)+1 {
		t.Fatalf("restore count: %d, %v", len(restored), err)
	}
	for _, record := range restored {
		if record.ID == a.ID && record.Result == "correct" && record.Mode == "word-order" {
			return
		}
	}
	t.Fatal("historical result was changed or omitted")
}
