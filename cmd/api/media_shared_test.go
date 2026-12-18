package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func sharedAccountServer(t *testing.T) (*store, *mediaService, accountClient, accountClient) {
	s, dir := testStore(t)
	a := newAuth(s)
	m := newMediaService(s, dir, "", "go")
	root, private := http.NewServeMux(), http.NewServeMux()
	a.routes(root)
	a.libraryRoutes(private)
	s.routes(private)
	m.routes(private)
	root.Handle("/api/", a.require(private))
	server := httptest.NewServer(localOnly(root))
	t.Cleanup(server.Close)
	client := func() accountClient {
		jar, _ := cookiejar.New(nil)
		return accountClient{client: &http.Client{Jar: jar}, base: server.URL, t: t, auth: a}
	}
	return s, m, client(), client()
}
func resolveFor(t *testing.T, c accountClient, text, speed string) Media {
	t.Helper()
	status, body, _ := c.request("POST", "/api/media/resolve", map[string]any{"text": text, "speed": speed, "retry": true})
	if status != 200 {
		t.Fatalf("resolve: %d %s", status, body)
	}
	var media Media
	if err := json.Unmarshal(body, &media); err != nil {
		t.Fatal(err)
	}
	return media
}

func TestSharedAudioAcrossAccountsAndPrivateUploads(t *testing.T) {
	s, m, a, b := sharedAccountServer(t)
	ua := registerAccount(t, a, "parent")
	ub := registerAccount(t, b, "child")
	first := resolveFor(t, a, "boy", "normal")
	if first.Scope != "shared" {
		t.Fatal("TTS is not shared")
	}
	if status, _, _ := b.request("GET", "/api/media/"+first.ID, nil); status != 404 {
		t.Fatal("unrequested resource metadata leaked")
	}
	second := resolveFor(t, b, "  boy  ", "normal")
	if first.ID != second.ID || queuedLen(m) != 1 {
		t.Fatal("cross-account generation duplicated")
	}
	ready, err := m.saveAudio(first, wave())
	if err != nil {
		t.Fatal(err)
	}
	second = resolveFor(t, b, "boy", "normal")
	if second.URL != ready.URL || second.Status != "ready" {
		t.Fatal("existing shared recording not reused")
	}
	if status, body, _ := b.request("GET", ready.URL, nil); status != 200 || !bytes.Equal(body, wave()) {
		t.Fatal("second account cannot download shared recording")
	}
	// 方案 A：slow 请求归一为 normal（播放端 0.8 调速），与正常条目共用同一 ID。
	if slow := resolveFor(t, b, "boy", "slow"); slow.ID != ready.ID || slow.Speed != "normal" {
		t.Fatal("slow 未归一到正常条目")
	}
	if sharedMediaID("boy", "normal", "python") == ready.ID {
		t.Fatal("engine versions collided")
	}
	changed := wave()
	changed[44] = 7
	request, _ := http.NewRequest("POST", a.base+"/api/media/upload?text=boy&speed=normal", bytes.NewReader(changed))
	request.Header.Set("Content-Type", "audio/wav")
	response, err := a.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	var uploaded Media
	json.Unmarshal(body, &uploaded)
	if response.StatusCode != 200 || uploaded.ID == ready.ID || uploaded.Scope != "personal" {
		t.Fatal("upload overwrote shared recording", string(body))
	}
	if result := resolveFor(t, a, "boy", "normal"); result.ID != uploaded.ID {
		t.Fatal("personal upload not selected")
	}
	if result := resolveFor(t, b, "boy", "normal"); result.ID != ready.ID {
		t.Fatal("upload affected another account")
	}
	for _, path := range []string{"/api/media/" + uploaded.ID, uploaded.URL} {
		if status, _, _ := b.request("GET", path, nil); status != 404 {
			t.Fatal("private upload exposed", path)
		}
	}
	_, body, _ = a.request("GET", "/api/media", nil)
	var listing []Media
	json.Unmarshal(body, &listing)
	for _, item := range listing {
		if item.Text == "boy" && item.Speed == "normal" && item.ID != uploaded.ID {
			t.Fatal("shared recording hid personal upload in list")
		}
	}
	// Legacy import endpoint is disabled and must never grant another user's private recordings.
	privateB, err := m.saveUpload(ub.ID, "a private sentence", "normal", changed)
	if err != nil {
		t.Fatal(err)
	}
	s.Exec("INSERT INTO media_access(user_id,media_id) VALUES(?,?)", ub.ID, privateB.ID)
	if status, _, _ := a.request("POST", "/api/auth/import-legacy", map[string]bool{}); status != 403 {
		t.Fatal("legacy import must be disabled")
	}
	var granted int
	s.QueryRow("SELECT count(*) FROM media_access WHERE user_id=? AND media_id=?", ua.ID, privateB.ID).Scan(&granted)
	if granted != 0 {
		t.Fatal("legacy import granted another user's private upload")
	}
	files, _ := filepath.Glob(filepath.Join(m.directory, "audio", ready.ID+"-*.wav"))
	if len(files) != 1 {
		t.Fatal("more than one default WAV", files)
	}
}

func TestConcurrentSharedRequestsQueueOnlyOnce(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		owner := strings.Repeat("x", i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.resolve("boy", "normal", true, owner); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if queuedLen(m) != 1 {
		t.Fatal("shared request burst duplicated generation jobs")
	}
}

func TestLegacyAudioMigrationMergesFilesAndPreservesUploads(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	legacy := func(owner, text, speed, provider, source string) Media {
		m := Media{ID: legacyMediaID("account:"+owner+"\n"+text, speed, provider), Text: text, Speed: speed, Voice: "Heart", Source: source}
		saved, err := (&mediaService{store: s, directory: dir}).saveAudio(m, wave())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Exec("INSERT INTO media_access(user_id,media_id) VALUES(?,?)", owner, m.ID); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	oldA := legacy("alice", "boy", "normal", "go", "kokoro-go")
	oldB := legacy("bob", "boy", "normal", "go", "kokoro-go")
	legacy("alice", "boy", "slow", "go", "kokoro-go")
	python := legacy("alice", "boy", "normal", "python", "kokoro-python")
	upload := legacy("charlie", "boy", "normal", "go", "upload")
	unknown := Media{ID: strings.Repeat("f", 64), Text: "unknown-version", Speed: "normal", Source: "kokoro-go"}
	m.saveAudio(unknown, wave())
	m = newMediaService(s, dir, "", "go")
	canonical := m.id("boy", "normal")
	if m.canonicalID(oldA.ID) != canonical || m.canonicalID(oldB.ID) != canonical {
		t.Fatal("old IDs were not aliased")
	}
	var shared Media
	if s.get("media", canonical, &shared) != nil || !m.verifiedRecording(shared) {
		t.Fatal("shared replacement missing or invalid")
	}
	for _, owner := range []string{"alice", "bob"} {
		var count int
		s.QueryRow("SELECT count(*) FROM media_access WHERE user_id=? AND media_id=?", owner, canonical).Scan(&count)
		if count != 1 {
			t.Fatal("permission lost", owner)
		}
	}
	for _, old := range []Media{oldA, oldB, python} {
		if _, err := os.Stat(m.filename(old)); !os.IsNotExist(err) {
			t.Fatal("duplicate legacy WAV retained", old.ID)
		}
	}
	if _, err := os.Stat(m.filename(upload)); err != nil {
		t.Fatal("private upload was removed")
	}
	if result, err := m.resolve("boy", "normal", true, "charlie"); err != nil || result.ID != upload.ID || result.Scope != "personal" {
		t.Fatal("legacy upload selection lost", err)
	}
	var preserved Media
	if s.get("media", unknown.ID, &preserved) != nil {
		t.Fatal("unknown historical version was incorrectly migrated")
	}
	// Old URLs remain usable with the same revision, and a second startup is idempotent.
	mux := http.NewServeMux()
	m.routes(mux)
	w := httptest.NewRecorder()
	// 旧 URL 仍对已有授权的原所有者 bob 可用（媒体访问已 fail-closed，需带用户上下文）。
	bobReq := httptest.NewRequest("GET", oldB.URL, nil).WithContext(context.WithValue(context.Background(), userContextKey{}, &User{ID: "bob"}))
	mux.ServeHTTP(w, bobReq)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), wave()) {
		t.Fatal("old audio link broke", w.Code)
	}
	before, _ := filepath.Glob(filepath.Join(dir, "audio", "*.wav"))
	newMediaService(s, dir, "", "python")
	after, _ := filepath.Glob(filepath.Join(dir, "audio", "*.wav"))
	if len(before) != 5 || len(after) != len(before) {
		t.Fatal("migration did not deduplicate files or is not idempotent", len(before), len(after))
	}
}

func TestAudioMigrationRollbackAndResume(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	old := Media{ID: legacyMediaID("boy", "normal", "go"), Text: "boy", Speed: "normal", Source: "kokoro-go"}
	old, _ = m.saveAudio(old, wave())
	_, err := s.Exec(`CREATE TRIGGER fail_audio_migration BEFORE INSERT ON media WHEN NEW.id!='` + old.ID + `' BEGIN SELECT RAISE(ABORT,'test failure'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.migrateSharedAudio(); err == nil {
		t.Fatal("injected migration failure was ignored")
	}
	var stillThere Media
	if s.get("media", old.ID, &stillThere) != nil || !m.verifiedRecording(stillThere) {
		t.Fatal("failed migration damaged the old recording")
	}
	s.Exec("DROP TRIGGER fail_audio_migration")
	if err := m.migrateSharedAudio(); err != nil {
		t.Fatal(err)
	}
	if m.canonicalID(old.ID) != m.id("boy", "normal") {
		t.Fatal("migration did not resume")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "audio", "*.wav"))
	if len(files) != 1 {
		t.Fatal("interrupted migration retained duplicate files", len(files))
	}
}
