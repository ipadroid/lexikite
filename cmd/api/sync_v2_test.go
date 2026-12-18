package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// R13 第三步：增量同步 v2 服务端测试（迁移 0006、三表、变更产生、三端点）。

const (
	syncV2OwnerA   = "sync-owner-a"
	syncV2OwnerB   = "sync-owner-b"
	syncV2LearnerA = "sync-learner-a"
	syncV2LearnerB = "sync-learner-b"
	syncV2LearnerC = "sync-learner-c"
)

func syncV2User(id, learnerID, mode string) *User {
	return &User{ID: id, Username: id, DisplayName: id, Role: "user", SessionMode: mode, ActiveLearnerID: learnerID}
}

func syncV2Parent(owner, learner string) *User { return syncV2User(owner, learner, sessionModeParent) }
func syncV2Student(owner, learner string) *User {
	return syncV2User(owner, learner, sessionModeStudent)
}

func syncV2Seed(t *testing.T, s *store) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, u := range []string{syncV2OwnerA, syncV2OwnerB} {
		if _, err := s.Exec(`INSERT OR IGNORE INTO users(id,username,display_name,password_hash,role,created_at) VALUES(?,?,?,?,?,?)`,
			u, u, u, []byte("x"), "user", now); err != nil {
			t.Fatalf("seed user %s: %v", u, err)
		}
	}
	for _, l := range []struct{ id, owner string }{
		{syncV2LearnerA, syncV2OwnerA}, {syncV2LearnerB, syncV2OwnerA}, {syncV2LearnerC, syncV2OwnerB},
	} {
		if _, err := s.Exec(`INSERT OR IGNORE INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at) VALUES(?,?,?,?,?,0,?,?)`,
			l.id, l.owner, "孩子-"+l.id, "#000", "child", now, now); err != nil {
			t.Fatalf("seed learner %s: %v", l.id, err)
		}
	}
}

func syncV2Mux(s *store) *http.ServeMux {
	mux := http.NewServeMux()
	s.routes(mux)
	s.collectionRoutes(mux)
	return mux
}

func syncV2Do(t *testing.T, mux http.Handler, user *User, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = bytes.NewReader([]byte(v))
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if user != nil {
		req = req.WithContext(context.WithValue(req.Context(), userContextKey{}, user))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

type syncV2ChangesResp struct {
	Items      []syncV2ChangeItem `json:"items"`
	NextCursor string             `json:"nextCursor"`
	HasMore    bool               `json:"hasMore"`
	Watermark  int64              `json:"watermark"`
}

type syncV2MetaResp struct {
	Watermark       int64  `json:"watermark"`
	Cursor          string `json:"cursor"`
	ProtocolVersion int    `json:"protocolVersion"`
}

func syncV2GetChanges(t *testing.T, mux http.Handler, user *User, query string) syncV2ChangesResp {
	t.Helper()
	path := "/api/sync/v2/changes"
	if query != "" {
		path += "?" + query
	}
	rec := syncV2Do(t, mux, user, "GET", path, nil)
	if rec.Code != 200 {
		t.Fatalf("changes %s -> %d %s", path, rec.Code, rec.Body.String())
	}
	var resp syncV2ChangesResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("changes decode: %v (%s)", err, rec.Body.String())
	}
	if resp.Items == nil {
		resp.Items = []syncV2ChangeItem{}
	}
	return resp
}

func syncV2GetMeta(t *testing.T, mux http.Handler, user *User) syncV2MetaResp {
	t.Helper()
	rec := syncV2Do(t, mux, user, "GET", "/api/sync/v2/meta", nil)
	if rec.Code != 200 {
		t.Fatalf("meta -> %d %s", rec.Code, rec.Body.String())
	}
	var resp syncV2MetaResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("meta decode: %v", err)
	}
	return resp
}

func syncV2Card(id, word string) Card {
	return Card{ID: id, Word: word, IPA: "/x/", Meaning: "意思-" + word, Type: "word", Emoji: "🍎"}
}

func syncV2Attempt(id, cardID, learnerID, answer string) Attempt {
	return Attempt{
		ID: id, CardID: cardID, LearnerID: learnerID, Mode: "translate", Answer: answer,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), RuleVersion: 1,
	}
}

func syncV2ChangesFor(resp syncV2ChangesResp, kind, id string) []syncV2ChangeItem {
	out := []syncV2ChangeItem{}
	for _, item := range resp.Items {
		if item.Kind == kind && item.ID == id {
			out = append(out, item)
		}
	}
	return out
}

type syncV2MutationResult struct {
	MutationID    string          `json:"mutationId"`
	Kind          string          `json:"kind"`
	ID            string          `json:"id"`
	Status        string          `json:"status"`
	Version       int64           `json:"version"`
	ServerVersion int64           `json:"serverVersion"`
	ServerRecord  json.RawMessage `json:"serverRecord"`
	Record        json.RawMessage `json:"record"`
	Op            string          `json:"op"`
	Message       string          `json:"message"`
}

func syncV2PostMutations(t *testing.T, mux http.Handler, user *User, mutations []any) []syncV2MutationResult {
	t.Helper()
	body, err := json.Marshal(map[string]any{"mutations": mutations})
	if err != nil {
		t.Fatal(err)
	}
	rec := syncV2Do(t, mux, user, "POST", "/api/sync/v2/mutations", string(body))
	if rec.Code != 200 {
		t.Fatalf("mutations -> %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Results []syncV2MutationResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("mutations decode: %v (%s)", err, rec.Body.String())
	}
	return resp.Results
}

func syncV2MutationMap(mutationID, kind, id string, baseVersion int64, op string, body any) map[string]any {
	m := map[string]any{"mutationId": mutationID, "kind": kind, "id": id, "baseVersion": baseVersion, "op": op}
	if body != nil {
		m["body"] = body
	}
	return m
}

func TestSyncV2Migration0006Tables(t *testing.T) {
	s, _ := testStore(t)
	for _, table := range []string{"record_versions", "sync_changes", "sync_receipts"} {
		if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table); got != 1 {
			t.Fatalf("table %s missing", table)
		}
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM schema_migrations WHERE version=6"); got != 1 {
		t.Fatalf("migration 6 not applied")
	}
}

func TestSyncV2OldWritesProduceChanges(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)

	// 旧端点保存卡片 -> changes 可见 version=1；再存 -> version=2。
	rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("vc-card-1", "apple"))
	if rec.Code != 201 {
		t.Fatalf("POST /api/cards -> %d %s", rec.Code, rec.Body.String())
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	items := syncV2ChangesFor(resp, "cards", "vc-card-1")
	if len(items) != 1 || items[0].Version != 1 || items[0].Op != "upsert" {
		t.Fatalf("first card change = %+v", items)
	}
	var gotCard Card
	if err := json.Unmarshal(items[0].Body, &gotCard); err != nil || gotCard.Word != "apple" {
		t.Fatalf("change body = %s err=%v", items[0].Body, err)
	}

	rec = syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("vc-card-1", "apples"))
	if rec.Code != 201 {
		t.Fatalf("POST /api/cards again -> %d %s", rec.Code, rec.Body.String())
	}
	resp = syncV2GetChanges(t, mux, parent, "since="+resp.NextCursor)
	items = syncV2ChangesFor(resp, "cards", "vc-card-1")
	if len(items) != 1 || items[0].Version != 2 {
		t.Fatalf("second card change = %+v all=%+v", items, resp.Items)
	}

	// 卡片库保存 + 软删产生递增版本与 delete op。
	coll := Collection{ID: "vc-coll-1", Name: "卡片库一"}
	if rec := syncV2Do(t, mux, parent, "POST", "/api/collections", coll); rec.Code != 200 {
		t.Fatalf("POST /api/collections -> %d %s", rec.Code, rec.Body.String())
	}
	deleted := coll
	deleted.Deleted = true
	if rec := syncV2Do(t, mux, parent, "POST", "/api/collections", deleted); rec.Code != 200 {
		t.Fatalf("POST deleted collection -> %d %s", rec.Code, rec.Body.String())
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items = syncV2ChangesFor(resp, "collections", "vc-coll-1")
	if len(items) != 2 || items[0].Version != 1 || items[1].Version != 2 || items[1].Op != "delete" {
		t.Fatalf("collection changes = %+v", items)
	}

	// 卡片软删（body.deleted）产生递增版本 + delete。
	delCard := syncV2Card("vc-card-1", "apples")
	delCard.Deleted = true
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", delCard); rec.Code != 201 {
		t.Fatalf("POST deleted card -> %d %s", rec.Code, rec.Body.String())
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items = syncV2ChangesFor(resp, "cards", "vc-card-1")
	if len(items) != 3 || items[2].Version != 3 || items[2].Op != "delete" {
		t.Fatalf("card soft-delete changes = %+v", items)
	}

	// attempt 经旧端点双写只产生一条 change；同内容重存不重复记。
	att := syncV2Attempt("vc-att-1", "vc-card-1", syncV2LearnerA, "apples")
	if rec := syncV2Do(t, mux, parent, "POST", "/api/attempts", att); rec.Code != 200 {
		t.Fatalf("POST /api/attempts -> %d %s", rec.Code, rec.Body.String())
	}
	if rec := syncV2Do(t, mux, parent, "POST", "/api/attempts", att); rec.Code != 200 {
		t.Fatalf("POST /api/attempts retry -> %d %s", rec.Code, rec.Body.String())
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	items = syncV2ChangesFor(resp, "attempts", "vc-att-1")
	if len(items) != 1 || items[0].LearnerID != syncV2LearnerA || items[0].Version != 1 {
		t.Fatalf("attempt changes = %+v", items)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=? AND id=?", syncV2OwnerA, "vc-att-1"); n != 1 {
		t.Fatalf("attempts_v2 rows = %d", n)
	}
}

func TestSyncV2MutationsAttemptIdempotentAndConflict(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("mut-card-1", "banana")); rec.Code != 201 {
		t.Fatalf("seed card -> %d %s", rec.Code, rec.Body.String())
	}
	att := syncV2Attempt("mut-att-1", "mut-card-1", syncV2LearnerA, "banana")
	att.Result = "incorrect" // 客户端结果不可信，服务端重判为 correct。
	mut := syncV2MutationMap("mut-att-m1", "attempts", att.ID, 0, "upsert", att)
	results := syncV2PostMutations(t, mux, parent, []any{mut})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 1 {
		t.Fatalf("attempt mutation = %+v", results)
	}
	var saved Attempt
	if err := json.Unmarshal(results[0].Record, &saved); err != nil || saved.Result != "correct" {
		t.Fatalf("saved attempt = %+v err=%v raw=%s", saved, err, results[0].Record)
	}

	// 同 mutationId + 同内容重放：同一结果、不重复记 change。
	results = syncV2PostMutations(t, mux, parent, []any{mut})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 1 {
		t.Fatalf("attempt replay = %+v", results)
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "attempts", "mut-att-1"); len(items) != 1 {
		t.Fatalf("attempt changes after replay = %+v", items)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=? AND id=?", syncV2OwnerA, "mut-att-1"); n != 1 {
		t.Fatalf("attempts_v2 rows = %d", n)
	}

	// 同 attempt ID 异内容（新 mutationId）：冲突结果，不新增记录。
	other := att
	other.Answer = "wrong"
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("mut-att-m2", "attempts", att.ID, 0, "upsert", other)})
	if len(results) != 1 || results[0].Status != "conflict" {
		t.Fatalf("attempt diff-content = %+v", results)
	}
	if results[0].ServerVersion == 0 || len(results[0].ServerRecord) == 0 {
		t.Fatalf("attempt conflict lacks server version/record: %+v", results[0])
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "attempts", "mut-att-1"); len(items) != 1 {
		t.Fatalf("attempt changes after conflict = %+v", items)
	}
}

func TestSyncV2MutationsCardCASReceiptsAndDelete(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("cas-card-1", "cat")); rec.Code != 201 {
		t.Fatalf("seed card -> %d %s", rec.Code, rec.Body.String())
	}

	edited := syncV2Card("cas-card-1", "cats")
	m1 := syncV2MutationMap("cas-m1", "cards", "cas-card-1", 1, "upsert", edited)
	results := syncV2PostMutations(t, mux, parent, []any{m1})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 2 {
		t.Fatalf("CAS ok = %+v", results)
	}

	// 回执重放：同 mutationId+同 digest 返回同一结果，不重复递增版本。
	results = syncV2PostMutations(t, mux, parent, []any{m1})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 2 {
		t.Fatalf("CAS replay = %+v", results)
	}
	// 异 digest：同 mutationId 不同内容被拒绝。
	evil := syncV2Card("cas-card-1", "dogs")
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("cas-m1", "cards", "cas-card-1", 2, "upsert", evil)})
	if len(results) != 1 || results[0].Status == "ok" {
		t.Fatalf("digest mismatch should be rejected = %+v", results)
	}
	var stored Card
	if err := s.scope(syncV2OwnerA).get("cards", "cas-card-1", &stored); err != nil || stored.Word != "cats" {
		t.Fatalf("stored card after digest abuse = %+v err=%v", stored, err)
	}

	// CAS baseVersion 不匹配：返回 serverVersion + serverRecord。
	stale := syncV2Card("cas-card-1", "cattle")
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("cas-m2", "cards", "cas-card-1", 1, "upsert", stale)})
	if len(results) != 1 || results[0].Status != "conflict" || results[0].ServerVersion != 2 {
		t.Fatalf("CAS conflict = %+v", results)
	}
	var serverCard Card
	if err := json.Unmarshal(results[0].ServerRecord, &serverCard); err != nil || serverCard.Word != "cats" {
		t.Fatalf("conflict serverRecord = %+v err=%v", serverCard, err)
	}

	// 正确 baseVersion 继续推进到 3。
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("cas-m3", "cards", "cas-card-1", 2, "upsert", syncV2Card("cas-card-1", "cattle"))})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 3 {
		t.Fatalf("CAS next = %+v", results)
	}

	// 硬删除（op=delete 无 body）：tombstone change，行删除。
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("cas-m4", "cards", "cas-card-1", 3, "delete", nil)})
	if len(results) != 1 || results[0].Status != "ok" || results[0].Version != 4 {
		t.Fatalf("hard delete = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='cards' AND id=?", syncV2OwnerA, "cas-card-1"); n != 0 {
		t.Fatalf("hard-deleted row still present")
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	items := syncV2ChangesFor(resp, "cards", "cas-card-1")
	if len(items) != 4 || items[3].Op != "delete" || items[3].Version != 4 {
		t.Fatalf("card changes after hard delete = %+v", items)
	}
}

func TestSyncV2ChangesPagination(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("page-card-%d", i)
		if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card(id, "word"+id)); rec.Code != 201 {
			t.Fatalf("seed %s -> %d %s", id, rec.Code, rec.Body.String())
		}
	}
	seen := map[string]bool{}
	var lastSeq int64
	cursor := ""
	for page := 0; page < 3; page++ {
		query := "limit=2"
		if cursor != "" {
			query = "limit=2&since=" + cursor
		}
		resp := syncV2GetChanges(t, mux, parent, query)
		if resp.Watermark <= 0 {
			t.Fatalf("page %d watermark = %d", page, resp.Watermark)
		}
		for _, item := range resp.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate %s across pages", item.ID)
			}
			if item.Seq <= lastSeq {
				t.Fatalf("seq not increasing: %d after %d", item.Seq, lastSeq)
			}
			seen[item.ID] = true
			lastSeq = item.Seq
		}
		cursor = resp.NextCursor
		if !resp.HasMore {
			break
		}
		if page == 2 {
			t.Fatalf("pagination did not terminate")
		}
	}
	if len(seen) != 5 {
		t.Fatalf("seen = %v", seen)
	}
	// 末页 cursor 再查：空页、hasMore=false（不重不漏的终点）。
	resp := syncV2GetChanges(t, mux, parent, "since="+cursor)
	if len(resp.Items) != 0 || resp.HasMore {
		t.Fatalf("terminal page = %+v", resp.Items)
	}
}

func TestSyncV2CursorScopeMismatch410(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parentA := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	if rec := syncV2Do(t, mux, parentA, "POST", "/api/cards", syncV2Card("scope-card-1", "scope")); rec.Code != 201 {
		t.Fatalf("seed -> %d %s", rec.Code, rec.Body.String())
	}
	meta := syncV2GetMeta(t, mux, parentA)
	if meta.Watermark <= 0 || meta.Cursor == "" {
		t.Fatalf("meta = %+v", meta)
	}
	// 同 scope 可用。
	if rec := syncV2Do(t, mux, parentA, "GET", "/api/sync/v2/changes?since="+meta.Cursor, nil); rec.Code != 200 {
		t.Fatalf("same scope cursor -> %d %s", rec.Code, rec.Body.String())
	}
	// 跨 owner / 跨 mode / 跨 learner 复用均 410。
	for name, user := range map[string]*User{
		"owner":   syncV2Parent(syncV2OwnerB, syncV2LearnerC),
		"mode":    syncV2Student(syncV2OwnerA, syncV2LearnerA),
		"learner": syncV2Parent(syncV2OwnerA, syncV2LearnerB),
	} {
		rec := syncV2Do(t, mux, user, "GET", "/api/sync/v2/changes?since="+meta.Cursor, nil)
		if rec.Code != 410 {
			t.Fatalf("%s cursor reuse -> %d %s, want 410", name, rec.Code, rec.Body.String())
		}
	}
	// 畸形 cursor 同样 410（要求重置快照而非静默当作从头）。
	if rec := syncV2Do(t, mux, parentA, "GET", "/api/sync/v2/changes?since=not-a-cursor", nil); rec.Code != 410 {
		t.Fatalf("malformed cursor -> %d %s", rec.Code, rec.Body.String())
	}
}

func TestSyncV2StudentVisibilityAndMutationGuards(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	studentA := syncV2Student(syncV2OwnerA, syncV2LearnerA)
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("stu-card-1", "dog")); rec.Code != 201 {
		t.Fatalf("seed card -> %d %s", rec.Code, rec.Body.String())
	}
	for _, att := range []Attempt{
		syncV2Attempt("stu-att-a", "stu-card-1", syncV2LearnerA, "dog"),
		syncV2Attempt("stu-att-b", "stu-card-1", syncV2LearnerB, "dog"),
	} {
		if rec := syncV2Do(t, mux, parent, "POST", "/api/attempts", att); rec.Code != 200 {
			t.Fatalf("seed attempt %s -> %d %s", att.ID, rec.Code, rec.Body.String())
		}
	}
	// 学生仅见本人 attempts 变更（卡片为家庭共享内容仍可见）。
	resp := syncV2GetChanges(t, mux, studentA, "")
	if items := syncV2ChangesFor(resp, "attempts", "stu-att-a"); len(items) != 1 {
		t.Fatalf("student own attempt changes = %+v", items)
	}
	if items := syncV2ChangesFor(resp, "attempts", "stu-att-b"); len(items) != 0 {
		t.Fatalf("student leaked other learner attempt = %+v", items)
	}
	if items := syncV2ChangesFor(resp, "cards", "stu-card-1"); len(items) != 1 {
		t.Fatalf("student shared card changes = %+v", items)
	}
	// 学生不能通过 mutations 写他人档案（逐项 forbidden）。
	other := syncV2Attempt("stu-att-forge", "stu-card-1", syncV2LearnerB, "dog")
	results := syncV2PostMutations(t, mux, studentA, []any{syncV2MutationMap("stu-m1", "attempts", other.ID, 0, "upsert", other)})
	if len(results) != 1 || results[0].Status != "forbidden" {
		t.Fatalf("student forge attempt = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts' AND id=?", syncV2OwnerA, other.ID); n != 0 {
		t.Fatalf("forged attempt was stored")
	}
	// 学生也不能通过 mutations 写卡片。
	results = syncV2PostMutations(t, mux, studentA, []any{syncV2MutationMap("stu-m2", "cards", "stu-card-1", 1, "upsert", syncV2Card("stu-card-1", "hacked"))})
	if len(results) != 1 || results[0].Status != "forbidden" {
		t.Fatalf("student card mutation = %+v", results)
	}
	// 学生写本人 attempt（body learnerId 为空）：服务端会话档案为准。
	mine := syncV2Attempt("stu-att-mine", "stu-card-1", "", "dog")
	results = syncV2PostMutations(t, mux, studentA, []any{syncV2MutationMap("stu-m3", "attempts", mine.ID, 0, "upsert", mine)})
	if len(results) != 1 || results[0].Status != "ok" {
		t.Fatalf("student own attempt mutation = %+v", results)
	}
	resp = syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "attempts", "stu-att-mine"); len(items) != 1 || items[0].LearnerID != syncV2LearnerA {
		t.Fatalf("student own attempt change learner = %+v", items)
	}
	// 顶层归属字段一律不信任：伪造 owner=ownerB 的家长 mutation 仍写 ownerA。
	forged := syncV2Card("stu-card-2", "fish")
	mut := syncV2MutationMap("stu-m4", "cards", "stu-card-2", 0, "upsert", forged)
	mut["owner"] = syncV2OwnerB
	mut["learnerId"] = syncV2LearnerC
	results = syncV2PostMutations(t, mux, parent, []any{mut})
	if len(results) != 1 || results[0].Status != "ok" {
		t.Fatalf("forged owner mutation = %+v", results)
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='cards' AND id='stu-card-2'", syncV2OwnerA); n != 1 {
		t.Fatalf("mutation not stored under session owner")
	}
	if n := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='cards' AND id='stu-card-2'", syncV2OwnerB); n != 0 {
		t.Fatalf("mutation forged into other owner")
	}
	// 家长写到家庭外 learnerId 的 attempt：逐项失败，不落库。
	ghost := syncV2Attempt("stu-att-ghost", "stu-card-1", "no-such-learner", "dog")
	results = syncV2PostMutations(t, mux, parent, []any{syncV2MutationMap("stu-m5", "attempts", ghost.ID, 0, "upsert", ghost)})
	if len(results) != 1 || results[0].Status == "ok" {
		t.Fatalf("ghost learner attempt = %+v", results)
	}
}

func TestSyncV2RestoreProducesChanges(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	backup := map[string]any{
		"version":        1,
		"collections":    []Collection{{ID: "rst-coll-1", Name: "恢复卡片库"}},
		"cards":          []Card{syncV2Card("rst-card-1", "restored")},
		"attempts":       []Attempt{syncV2Attempt("rst-att-1", "rst-card-1", syncV2LearnerA, "restored")},
		"courses":        []Course{},
		"courseSections": []CourseSection{},
	}
	raw, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	if rec := syncV2Do(t, mux, parent, "POST", "/api/restore", string(raw)); rec.Code != 200 {
		t.Fatalf("restore -> %d %s", rec.Code, rec.Body.String())
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "cards", "rst-card-1"); len(items) != 1 || items[0].Version != 1 {
		t.Fatalf("restore card changes = %+v", items)
	}
	if items := syncV2ChangesFor(resp, "collections", "rst-coll-1"); len(items) != 1 || items[0].Version != 1 {
		t.Fatalf("restore collection changes = %+v", items)
	}
	if items := syncV2ChangesFor(resp, "attempts", "rst-att-1"); len(items) != 1 || items[0].LearnerID != syncV2LearnerA {
		t.Fatalf("restore attempt changes = %+v", items)
	}
}

func TestSyncV2MutationsConcurrentCASExactlyOneWins(t *testing.T) {
	s, _ := testStore(t)
	syncV2Seed(t, s)
	mux := syncV2Mux(s)
	parent := syncV2Parent(syncV2OwnerA, syncV2LearnerA)
	if rec := syncV2Do(t, mux, parent, "POST", "/api/cards", syncV2Card("race-card-1", "race")); rec.Code != 201 {
		t.Fatalf("seed -> %d %s", rec.Code, rec.Body.String())
	}
	const workers = 8
	statuses := make([]string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			card := syncV2Card("race-card-1", fmt.Sprintf("race-%d", i))
			body, _ := json.Marshal(map[string]any{"mutations": []any{
				syncV2MutationMap(fmt.Sprintf("race-m%d", i), "cards", "race-card-1", 1, "upsert", card),
			}})
			req := httptest.NewRequest("POST", "/api/sync/v2/mutations", bytes.NewReader(body))
			req = req.WithContext(context.WithValue(req.Context(), userContextKey{}, parent))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != 200 {
				statuses[i] = fmt.Sprintf("http-%d", rec.Code)
				return
			}
			var resp struct {
				Results []syncV2MutationResult `json:"results"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Results) != 1 {
				statuses[i] = "bad-response"
				return
			}
			statuses[i] = resp.Results[0].Status
			_ = strings.TrimSpace
		}(i)
	}
	wg.Wait()
	okCount := 0
	for _, st := range statuses {
		if st == "ok" {
			okCount++
		} else if st != "conflict" {
			t.Fatalf("unexpected concurrent statuses = %v", statuses)
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent CAS winners = %d statuses=%v", okCount, statuses)
	}
	var stored Card
	if err := s.scope(syncV2OwnerA).get("cards", "race-card-1", &stored); err != nil {
		t.Fatal(err)
	}
	resp := syncV2GetChanges(t, mux, parent, "")
	if items := syncV2ChangesFor(resp, "cards", "race-card-1"); len(items) != 2 {
		t.Fatalf("race card changes = %+v stored=%+v", items, stored)
	}
}
