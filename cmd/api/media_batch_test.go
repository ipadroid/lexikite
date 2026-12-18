package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMediaBatchPersistsAndReusesSharedRecordings(t *testing.T) {
	s, dir := testStore(t)
	var calls atomic.Int32
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write(wave())
	}))
	defer engine.Close()
	public := s.scope("@public")
	total := mediaInteractiveQueueCapacity + mediaBackgroundQueueCapacity + 1
	for _, group := range []string{"original", "copy"} {
		if err := public.put("collections", group, Collection{ID: group}); err != nil {
			t.Fatal(err)
		}
		for i := range total + 2 {
			id := fmt.Sprintf("%s-%d", group, i)
			card := Card{ID: id, CollectionID: group, Word: fmt.Sprintf("item %d", i%total)}
			if i == total+1 {
				card.Word = strings.Repeat("x", 301)
			}
			if err := public.put("cards", id, card); err != nil {
				t.Fatal(err)
			}
		}
	}
	submit := func(m *mediaService, group string) {
		t.Helper()
		mux := http.NewServeMux()
		m.batchRoutes(mux)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("POST", "/api/admin/media/batches/"+group+"/normal", strings.NewReader("{}")))
		if response.Code != 202 || strings.Contains(response.Body.String(), "/file") || calls.Load() != 0 {
			t.Fatalf("submit did more than persist the batch: %d %s", response.Code, response.Body)
		}
	}
	m := newMediaService(s, dir, engine.URL)
	submit(m, "original")
	submit(m, "copy")
	if err := m.advanceBatches(context.Background()); err != nil {
		t.Fatal(err)
	}
	if queuedLen(m) != 1 {
		t.Fatal("duplicate queued item across collections")
	}
	// Restart after recording the first queued item, with no active HTTP client.
	m = newMediaService(s, dir, engine.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(15 * time.Second)
	hitLimit := false
	for {
		if err := m.advanceBatches(ctx); err != nil {
			t.Fatal(err)
		}
		var original, copy mediaBatch
		if err := s.get("media_batches", "normal:original", &original); err != nil {
			t.Fatal(err)
		}
		if err := s.get("media_batches", "normal:copy", &copy); err != nil {
			t.Fatal(err)
		}
		if original.Ready == total && copy.Ready == total {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch did not finish: %d/%d, %d/%d", original.Ready, total, copy.Ready, total)
		}
		m.mu.Lock()
		if m.backgroundBudgets[batchMediaOwner].count == mediaAccountLimit && len(m.pendingJobs) == 0 {
			hitLimit = true
			delete(m.backgroundBudgets, batchMediaOwner) // Advance the rate window without a minute-long sleep.
		}
		m.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	if !hitLimit || int(calls.Load()) != total {
		t.Fatalf("limit reached=%v, synthesis calls=%d, want %d", hitLimit, calls.Load(), total)
	}
	mux := http.NewServeMux()
	m.batchRoutes(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("GET", "/api/admin/media/batches/original/normal", nil))
	var status struct {
		Ready   int
		Running bool
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &status) != nil || status.Ready != total || status.Running {
		t.Fatalf("GET did not recover completed progress: %d %s", response.Code, response.Body)
	}
}

func TestMediaBatchRetryPreservesCompletedCount(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "")
	// 方案 A：批量恒归一 normal；旧 slow 路径提交也命中 normal 批次键。
	const id = "normal:original"
	retryAt := time.Now().Add(time.Hour).Unix()
	if err := s.put("media_batches", id, mediaBatch{
		Texts: []string{"success", "failure"}, Speed: "normal", Next: 2, Ready: 1,
		Failed: []string{"failure"}, RetryAt: retryAt,
	}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.batchRoutes(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("POST", "/api/admin/media/batches/original/slow", strings.NewReader(`{"retry":true}`)))
	var batch mediaBatch
	if err := s.get("media_batches", id, &batch); err != nil {
		t.Fatal(err)
	}
	if response.Code != 202 || len(batch.Texts) != 1 || batch.Texts[0] != "failure" ||
		batch.status()["total"] != 2 || batch.status()["ready"] != 1 || batch.StartAt != retryAt {
		t.Fatalf("retry did not preserve progress and cooldown: %d %s", response.Code, response.Body)
	}
	if err := m.advanceBatches(context.Background()); err != nil || queuedLen(m) != 0 {
		t.Fatalf("retry ran before cooldown: %v", err)
	}
	batch.StartAt = 0
	if err := s.put("media_batches", id, batch); err != nil {
		t.Fatal(err)
	}
	if err := m.advanceBatches(context.Background()); err != nil || queuedLen(m) != 1 {
		t.Fatalf("retry did not resume: %v", err)
	}
}
