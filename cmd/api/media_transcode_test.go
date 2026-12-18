package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
)

func TestGeneratedWAVPlaysWhileTranscodingAndRetiresAfterMP3(t *testing.T) {
	encoder, err := findMP3Encoder(t.Context(), "ffmpeg")
	if err != nil {
		t.Skipf("optional MP3 encoder unavailable: %v", err)
	}
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	started, release := make(chan struct{}), make(chan struct{})
	service.encode = func(ctx context.Context, wav []byte) ([]byte, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return encoder(ctx, wav)
		}
	}
	media, err := service.resolve("A short example", "normal", true)
	if err != nil || service.grantUser("reader", media.ID) != nil {
		t.Fatalf("queue recording: %v", err)
	}
	pcm := append(wave()[:44], make([]byte, 48000)...)
	binary.LittleEndian.PutUint32(pcm[4:], uint32(len(pcm)-8))
	binary.LittleEndian.PutUint32(pcm[40:], uint32(len(pcm)-44))
	wav, err := service.saveAudio(media, pcm)
	if err != nil || wav.fileFormat() != "wav" || wav.Status != "ready" {
		t.Fatalf("first available recording: %+v, %v", wav, err)
	}
	mux := http.NewServeMux()
	service.routes(mux)
	read := func(url, uid string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", url, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userContextKey{}, &User{ID: uid})))
		return w
	}
	done := make(chan error, 1)
	go func() { done <- service.runTranscodeTask(t.Context(), time.Now().Add(3*time.Second)) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("encoder not started: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("starting encoder timed out")
	}
	if response := read(wav.URL, "reader"); response.Code != 200 || response.Header().Get("Content-Type") != "audio/wav" || !bytes.Equal(response.Body.Bytes(), pcm) {
		t.Fatal("foreground WAV playback waited for MP3")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var mp3 Media
	if err := s.get("media", media.ID, &mp3); err != nil || mp3.Format != "mp3" || mp3.Bytes >= wav.Bytes/2 || mp3.SHA256 == wav.SHA256 {
		t.Fatalf("new compressed revision: %+v, %v", mp3, err)
	}
	if response := read(mp3.URL, "reader"); response.Code != 200 || response.Header().Get("Content-Type") != "audio/mpeg" || !validRecording("mp3", response.Body.Bytes()) {
		t.Fatal("MP3 download did not carry the correct format")
	}
	if read(wav.URL, "reader").Code != 200 || read(wav.URL, "other").Code != 404 || read(mp3.URL, "other").Code != 404 {
		t.Fatal("grace period or media access was incorrect")
	}
	// Restart before the grace period expires, then process persisted cleanup.
	restarted := newMediaService(s, dir, "", "go")
	if err := restarted.runTranscodeTask(t.Context(), time.Now().Add(retiredWAVGrace+time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(service.filename(wav)); !errors.Is(err, os.ErrNotExist) || read(wav.URL, "reader").Code != 409 || read(mp3.URL, "reader").Code != 200 {
		t.Fatal("retired WAV was not safely removed")
	}
}

func TestFailedTranscodeKeepsReadyWAVAndRetriesLater(t *testing.T) {
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	calls := 0
	service.encode = func(context.Context, []byte) ([]byte, error) {
		calls++
		return nil, errors.New("test encoder failure")
	}
	media, err := service.resolve("apple", "slow", true)
	if err != nil {
		t.Fatal(err)
	}
	wav, err := service.saveAudio(media, wave())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(3 * time.Second)
	if err := service.runTranscodeTask(t.Context(), now); err == nil {
		t.Fatal("encoding failure lost")
	}
	if err := service.runTranscodeTask(t.Context(), now); err != nil || calls != 1 {
		t.Fatalf("failed job did not wait before retrying: %d, %v", calls, err)
	}
	current, err := service.resolve("apple", "slow", true)
	if err != nil || current.URL != wav.URL || !service.verifiedRecording(current) {
		t.Fatal("WAV was discarded after failed encoding")
	}
}

func TestScheduledPreparationUsesOneSharedJobAndRespectsForeground(t *testing.T) {
	s, dir := testStore(t)
	if _, err := s.Exec("DELETE FROM user_records WHERE owner='@public' AND kind='cards'"); err != nil {
		t.Fatal(err)
	}
	published := Collection{ID: "published", Name: "Public", Published: true}
	if err := s.scope("@public").put("collections", published.ID, published); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		owner string
		card  Card
	}{
		{"one", Card{ID: "first", Type: "sentence", Word: "A dog runs."}},
		{"two", Card{ID: "same", Type: "word", Word: "dog"}},
		{"two", Card{ID: "deleted", Type: "word", Word: "deleted", Deleted: true}},
		{"two", Card{ID: "deleted-after-scan", Type: "word", Word: "removed later"}},
		{"@public", Card{ID: "draft", Type: "word", Word: "draft", CollectionID: "missing"}},
		{"@public", Card{ID: "active", Type: "word", Word: "active", CollectionID: published.ID}},
	} {
		if err := s.scope(fixture.owner).put("cards", fixture.card.ID, fixture.card); err != nil {
			t.Fatal(err)
		}
	}
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer engine.Close()
	service := newMediaService(s, dir, engine.URL, "go")
	var scan preparationScan
	foreground, err := service.resolve("foreground", "slow", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.prepareNext(t.Context(), &scan); err != nil || queuedLen(service) != 1 || popQueuedID(service) != foreground.ID {
		t.Fatal("scheduled jobs overtook a user request")
	}
	var generated []string
	for index := range 8 {
		if err := service.prepareNext(t.Context(), &scan); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if err := s.scope("two").put("cards", "deleted-after-scan",
				Card{ID: "deleted-after-scan", Type: "word", Word: "removed later", Deleted: true}); err != nil {
				t.Fatal(err)
			}
		}
		if queuedLen(service) > 1 {
			t.Fatal("more than one automatic job queued")
		}
		if queuedLen(service) == 1 {
			var media Media
			if err := s.get("media", popQueuedID(service), &media); err != nil {
				t.Fatal(err)
			}
			if _, err := service.saveAudio(media, wave()); err != nil {
				t.Fatal(err)
			}
			// 模拟 worker 完成清理 pending，并推进后台限额窗口（等价生产中分钟级 tick 间隔），
			// 使同一 owner 的后续预热片段可在限额恢复后继续生成。
			service.mu.Lock()
			owner := service.pendingJobs[media.ID].owner
			delete(service.pendingJobs, media.ID)
			delete(service.backgroundBudgets, owner)
			service.mu.Unlock()
			generated = append(generated, media.Text)
		}
	}
	if want := []string{"A dog runs.", "A", "dog", "runs", "active"}; !slices.Equal(generated, want) {
		t.Fatalf("unexpected scheduled content: %v", generated)
	}
	for _, owner := range []string{"one", "two"} {
		var grant int
		if err := s.QueryRow("SELECT 1 FROM media_access WHERE user_id=? AND media_id=?", owner, service.id("dog", "normal")).Scan(&grant); err != nil {
			t.Fatalf("shared recording unavailable for its card owner: %v", err)
		}
	}
	var grants int
	if err := s.QueryRow("SELECT count(*) FROM media_access WHERE user_id NOT IN ('one','two')").Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("unexpected automatic grants: %d, %v", grants, err)
	}
}

func TestMediaAdmissionIsolatedByAccount(t *testing.T) {
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	ready, err := service.resolve("cached", "normal", true, "family-two")
	if err != nil {
		t.Fatal(err)
	}
	popQueuedID(service)
	if _, err := service.saveAudio(ready, wave()); err != nil {
		t.Fatal(err)
	}
	for i := range mediaAccountLimit {
		if _, err := service.resolve("cold "+string(rune('a'+i)), "normal", true, "family-one"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.resolve("overflow", "normal", true, "family-one"); !errors.Is(err, errMediaCapacity) {
		t.Fatalf("expected capacity error, got %v", err)
	}
	if records, err := s.list("media"); err != nil || len(records) != mediaAccountLimit+1 {
		t.Fatalf("rejected request persisted: %d records, %v", len(records), err)
	}
	for _, owner := range []string{"family-one", "family-two"} {
		if media, err := service.resolve("cached", "normal", true, owner); err != nil || media.Status != "ready" {
			t.Fatalf("ready playback for %s: %+v, %v", owner, media, err)
		}
	}
	if _, err := service.resolve("overflow", "normal", true, "family-two"); err != nil {
		t.Fatal(err)
	}
}
