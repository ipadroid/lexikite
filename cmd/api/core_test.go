package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) (*store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := openStore(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	os.MkdirAll(filepath.Join(dir, "audio"), 0700)
	return s, dir
}
func wave() []byte {
	b := make([]byte, 46)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 38)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 24000)
	binary.LittleEndian.PutUint32(b[28:], 48000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], 2)
	return b
}
func TestMediaDedupAndValidation(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "")
	a, _ := m.resolve("apple", "normal", true)
	b, _ := m.resolve(" apple ", "normal", true)
	if a.ID != b.ID || queuedLen(m) != 1 {
		t.Fatal("duplicate job")
	}
	if !validWAV(wave()) || validWAV(wave()[:44]) || validWAV([]byte("<html>error</html>")) {
		t.Fatal("WAV validation")
	}
	saved, err := m.saveAudio(a, wave())
	if err != nil || saved.Status != "ready" {
		t.Fatal(err)
	}
	again, _ := m.resolve("apple", "normal", true)
	if again.SHA256 != saved.SHA256 || queuedLen(m) != 1 {
		t.Fatal("regenerated ready audio")
	}
	os.Remove(m.filename(saved))
	missing, _ := m.resolve("apple", "normal", false)
	if missing.Status != "failed" {
		t.Fatal("missing file reported ready")
	}
	m.resolve("apple", "normal", true)
	if queuedLen(m) != 2 {
		t.Fatal("failed retry not queued")
	}
}
func TestInterruptedMedia(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "")
	a, _ := m.resolve("apple", "slow", true)
	newMediaService(s, dir, "")
	var stored Media
	s.get("media", a.ID, &stored)
	if stored.Status != "interrupted" || stored.RetryAfter != 0 {
		t.Fatal("interrupted job stuck or not immediately recoverable")
	}
}

func TestEngineStatusReportsTemporaryUnavailability(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "worker warming up", http.StatusServiceUnavailable)
	}))
	defer engine.Close()
	s, dir := testStore(t)
	mux := http.NewServeMux()
	newMediaService(s, dir, engine.URL, "go").routes(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/api/engine", nil))
	var status struct {
		Ready   bool
		Message string
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &status) != nil ||
		status.Ready || !strings.Contains(status.Message, "请稍后重试") || strings.Contains(status.Message, "make") {
		t.Fatalf("unexpected status for unavailable worker: %d %s", response.Code, response.Body.String())
	}
}
func TestAttemptsAreAuthoritativeAndIdempotent(t *testing.T) {
	s, _ := testStore(t)
	// 显式 V1：保留 V1 吞掉句末感叹号的历史语义断言（未填版本的新作答默认 V2，见 grading_v2_test.go）。
	a := Attempt{ID: "attempt", CardID: "apple", Mode: "translate", Answer: " APPLE! ", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Result: "incorrect", RuleVersion: 1}
	saved, err := s.saveAttempt(a)
	if err != nil || saved.Result != "correct" {
		t.Fatal(saved, err)
	}
	a.Answer = "wrong"
	saved, err = s.saveAttempt(a)
	if err != nil || saved.Result != "correct" {
		t.Fatal("retry changed existing attempt")
	}
	items, _ := s.list("attempts")
	if len(items) != 1 {
		t.Fatal("duplicate attempt")
	}
	a.ID = "hint"
	a.Answer = "apple"
	a.Hint = true
	saved, err = s.saveAttempt(a)
	if err != nil || saved.Result != "assisted" {
		t.Fatal("hint counted as independent")
	}
}

func TestEnglishToChineseAttemptsUseChineseReference(t *testing.T) {
	s, _ := testStore(t)
	card := seedCards[0]
	card.Meaning = "n. 苹果，苹果树；水果"
	card.Answers = []string{"fruit"}
	if err := s.put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		answer, expected string
		hint             bool
	}{
		{"苹　果树！", "correct", false},
		{"水果。", "assisted", true},
		{"fruit", "incorrect", false},
	} {
		a := Attempt{ID: randomID(), CardID: card.ID, Mode: "en-to-zh", Answer: tc.answer,
			Hint: tc.hint, Result: "correct", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		saved, err := s.saveAttempt(a)
		if err != nil || saved.Result != tc.expected || saved.Mode != "en-to-zh" {
			t.Fatalf("unexpected server result for %q: %+v, %v", tc.answer, saved, err)
		}
	}
	sentence := seedCards[5]
	sentence.Meaning = "今天有苹果，明天也有。"
	for answer, expected := range map[string]string{"今天有苹果, 明天也有!": "correct", "今天有苹果": "different"} {
		if got := grade(sentence, Attempt{Mode: "en-to-zh", Answer: answer}); got != expected {
			t.Fatalf("Chinese sentence result for %q: %s", answer, got)
		}
	}
}
func TestRestoreRollsBack(t *testing.T) {
	s, _ := testStore(t)
	// 恢复仅允许账号作用域路径：以 owner 作用域挂载，验证回滚语义不变。
	scoped := s.scope("rollback-owner")
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
		VALUES('rollback-learner','rollback-owner','回滚测试档案','#000000','child',0,?,?)`, now, now); err != nil {
		t.Fatalf("seed learner: %v", err)
	}
	mux := http.NewServeMux()
	scoped.routes(mux)
	body := `{"version":1,"legacyLearnerId":"rollback-learner","cards":[{"id":"new","word":"cat","meaning":"猫","type":"word"}],"attempts":[{"id":"bad","cardId":"missing","mode":"translate","createdAt":"2026-11-16T01:00:00Z"}]}`
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/restore", bytes.NewBufferString(body)))
	if rec.Code < 400 {
		t.Fatal("invalid import accepted")
	}
	var c Card
	if scoped.get("cards", "new", &c) == nil {
		t.Fatal("partial import persisted")
	}
}

func TestUploadedAudioHasRevisionAndRejectsHTML(t *testing.T) {
	s, dir := testStore(t)
	media := newMediaService(s, dir, "")
	mux := http.NewServeMux()
	media.routes(mux)
	// 直达 mux 时没有鉴权中间件，注入与上传者一致的用户上下文（媒体访问已 fail-closed）。
	ownerCtx := context.WithValue(context.Background(), userContextKey{}, &User{ID: "upload-owner"})
	upload := func(data []byte) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/media/upload?text=apple&speed=normal", bytes.NewReader(data)).WithContext(ownerCtx)
		mux.ServeHTTP(r, req)
		return r
	}
	if upload([]byte("<html>error</html>")).Code != 400 {
		t.Fatal("HTML accepted as recording")
	}
	first := upload(wave())
	if first.Code != 200 {
		t.Fatal(first.Body.String())
	}
	var a Media
	json.Unmarshal(first.Body.Bytes(), &a)
	changed := wave()
	changed[44] = 1
	second := upload(changed)
	var b Media
	json.Unmarshal(second.Body.Bytes(), &b)
	if a.ID != b.ID || a.URL == b.URL || b.Source != "upload" {
		t.Fatal("upload revision not changed")
	}
	if _, err := os.Stat(media.filename(a)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired upload was not removed: %v", err)
	}
	old := httptest.NewRecorder()
	mux.ServeHTTP(old, httptest.NewRequest("GET", a.URL, nil).WithContext(ownerCtx))
	if old.Code != 409 {
		t.Fatal("stale revision served")
	}
	current := httptest.NewRecorder()
	mux.ServeHTTP(current, httptest.NewRequest("GET", b.URL, nil).WithContext(ownerCtx))
	if current.Code != 200 || !bytes.Equal(current.Body.Bytes(), changed) {
		t.Fatal("uploaded bytes not served")
	}

	// A tagged MPEG-1 Layer III recording replaces the same personal WAV.
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0x64})
	mp3 := append([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 0}, frame...)
	mp3 = append(mp3, frame...)
	if upload(mp3[:len(mp3)-1]).Code != 400 {
		t.Fatal("truncated MP3 accepted")
	}
	encoded := upload(mp3)
	var c Media
	if encoded.Code != 200 || json.Unmarshal(encoded.Body.Bytes(), &c) != nil || c.ID != b.ID || c.Format != "mp3" {
		t.Fatalf("MP3 not saved as the same personal recording: %d %s", encoded.Code, encoded.Body)
	}
	if _, err := os.Stat(media.filename(b)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replaced WAV was not removed: %v", err)
	}
	current = httptest.NewRecorder()
	mux.ServeHTTP(current, httptest.NewRequest("GET", c.URL, nil).WithContext(ownerCtx))
	if current.Code != 200 || current.Header().Get("Content-Type") != "audio/mpeg" || !bytes.Equal(current.Body.Bytes(), mp3) {
		t.Fatal("uploaded MP3 bytes or media type incorrect")
	}
}

func TestCollectionMembershipAndBackup(t *testing.T) {
	s, _ := testStore(t)
	mux := http.NewServeMux()
	s.routes(mux)
	s.collectionRoutes(mux)
	send := func(path string, body any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(body)
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest("POST", path, bytes.NewReader(data)))
		return r
	}
	c := Collection{ID: "grade3", Name: "三年级上册"}
	if send("/api/collections", c).Code != 200 {
		t.Fatal("cannot create collection")
	}
	c.Name = "三年级 · 英语"
	send("/api/collections", c)
	card := seedCards[0]
	card.CollectionID = c.ID
	if send("/api/cards", card).Code != 201 {
		t.Fatal("cannot move existing card")
	}
	var moved Card
	s.get("cards", card.ID, &moved)
	if moved.CollectionID != c.ID {
		t.Fatal("move discarded")
	}
	backup := httptest.NewRecorder()
	mux.ServeHTTP(backup, httptest.NewRequest("GET", "/api/backup", nil))
	fresh, _ := testStore(t)
	// 恢复仅允许账号作用域路径：以 owner 作用域挂载目标路由。
	targetScoped := fresh.scope("backup-target-owner")
	target := http.NewServeMux()
	targetScoped.routes(target)
	restored := httptest.NewRecorder()
	target.ServeHTTP(restored, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(backup.Body.Bytes())))
	if restored.Code != 200 {
		t.Fatal(restored.Body.String())
	}
	var collection Collection
	targetScoped.get("collections", c.ID, &collection)
	if collection.Name != c.Name {
		t.Fatal("collection absent from backup")
	}
	c.Archived = true
	send("/api/collections", c)
	if send("/api/cards", card).Code != 400 {
		t.Fatal("archived collection accepted")
	}
	card.CollectionID = ""
	if send("/api/cards", card).Code != 201 {
		t.Fatal("cannot ungroup")
	}
}
func TestWordOrderAttempts(t *testing.T) {
	s, _ := testStore(t)
	a := Attempt{ID: "word-order", CardID: "apple", Mode: "word-order", Answer: "apple", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	saved, err := s.saveAttempt(a)
	if err != nil || saved.Result != "correct" {
		t.Fatal(saved, err)
	}
	a.ID = "word-order-wrong"
	a.Answer = "appel"
	saved, err = s.saveAttempt(a)
	if err != nil || saved.Result != "incorrect" {
		t.Fatal(saved, err)
	}
	a.ID = "word-order-sentence"
	a.CardID = "sentence-apple"
	if _, err = s.saveAttempt(a); err == nil {
		t.Fatal("sentence accepted for letter sorting")
	}
}
