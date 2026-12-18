package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slow 请求归一：返回正常速 media、ID 与 normal 一致、引擎 payload 恒 1.0、只入队一次。
func TestSlowResolveNormalizesAndEngineGetsSpeedOne(t *testing.T) {
	s, dir := testStore(t)
	payloads := make(chan float64, 4)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var input struct {
			Speed float64 `json:"speed"`
		}
		if json.Unmarshal(body, &input) == nil {
			payloads <- input.Speed
		}
		_, _ = w.Write(wave())
	}))
	defer engine.Close()
	m := newMediaService(s, dir, engine.URL)
	normalID := m.id("apple", "normal")
	slow, err := m.resolve("apple", "slow", true)
	if err != nil {
		t.Fatal(err)
	}
	if slow.Speed != "normal" || slow.ID != normalID {
		t.Fatalf("slow 未归一为 normal: %+v want id=%s", slow, normalID)
	}
	again, err := m.resolve("apple", "normal", true)
	if err != nil || again.ID != slow.ID || queuedLen(m) != 1 {
		t.Fatalf("slow/normal 未共用同一任务: %+v len=%d", again, queuedLen(m))
	}
	// 正常速 ID 回归：归一不得改变既有 normal 的共享 ID。
	if normalID != sharedMediaID("apple", "normal", "python") {
		t.Fatal("normal 共享 ID 变化")
	}
	ctx, cancel := context.WithCancel(context.Background())
	go m.run(ctx)
	defer cancel()
	select {
	case speed := <-payloads:
		if speed != 1.0 {
			t.Fatalf("引擎 payload speed=%v want 1.0（不得再发 0.8）", speed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("worker 未调用引擎")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var stored Media
		if err := s.get("media", slow.ID, &stored); err == nil && stored.Status == "ready" {
			if stored.Speed != "normal" {
				t.Fatalf("生成后 Speed=%q want normal", stored.Speed)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("worker 未完成生成")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMediaBatchSlowPathNormalizesToNormal(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "")
	public := s.scope("@public")
	if err := public.put("collections", "original", Collection{ID: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := public.put("cards", "c1", Card{ID: "c1", CollectionID: "original", Word: "apple"}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.batchRoutes(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest("POST", "/api/admin/media/batches/original/slow", strings.NewReader("{}")))
	if response.Code != 202 {
		t.Fatalf("slow 批量提交应归一受理, code=%d body=%s", response.Code, response.Body)
	}
	var batch mediaBatch
	if err := s.get("media_batches", "normal:original", &batch); err != nil {
		t.Fatalf("批量任务未落 normal 键: %v", err)
	}
	if batch.Speed != "normal" {
		t.Fatalf("批量 Speed=%q want normal", batch.Speed)
	}
	var legacy mediaBatch
	if err := s.get("media_batches", "slow:original", &legacy); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("不应新建 slow 批量键, err=%v", err)
	}
	if err := m.advanceBatches(context.Background()); err != nil {
		t.Fatal(err)
	}
	if queuedLen(m) != 1 {
		t.Fatalf("批量推进应仅入队一任务, len=%d", queuedLen(m))
	}
	if id := popQueuedID(m); id != m.id("apple", "normal") {
		t.Fatalf("批量入队 ID=%s want normal ID", id)
	}
}
