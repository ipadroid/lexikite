package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
)

const batchMediaOwner = "@admin-media-batches"

type mediaBatch struct {
	PreviousReady int
	Texts         []string
	Speed         string
	Next          int
	Ready         int
	Failed        []string
	RetryAt       int64
	StartAt       int64
}

func (batch mediaBatch) status() map[string]any {
	return map[string]any{"total": len(batch.Texts) + batch.PreviousReady, "ready": batch.Ready + batch.PreviousReady, "failed": len(batch.Failed),
		"running": batch.Next < len(batch.Texts), "waitingUntil": batch.StartAt}
}

func (service *mediaService) batchRoutes(mux *http.ServeMux) {
	path := "/api/admin/media/batches/{collection}/{speed}"
	mux.HandleFunc("GET "+path, service.handleBatch)
	mux.HandleFunc("POST "+path, service.handleBatch)
}

func (service *mediaService) handleBatch(w http.ResponseWriter, r *http.Request) {
	collection, speed := r.PathValue("collection"), r.PathValue("speed")
	if !validMediaRequest("audio", speed) {
		http.Error(w, "语速无效", 400)
		return
	}
	// 方案 A：批量只生成正常速；旧 slow 路径归一到 normal 批次键。
	speed = normalizedMediaSpeed(speed)
	id := speed + ":" + collection
	service.batchMu.Lock()
	defer service.batchMu.Unlock()
	var batch mediaBatch
	err := service.store.get("media_batches", id, &batch)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "读取批量任务失败", 500)
		return
	}
	if r.Method == http.MethodGet || (err == nil && batch.Next < len(batch.Texts)) {
		writeJSON(w, 200, batch.status())
		return
	}
	var input struct {
		Retry bool `json:"retry"`
	}
	if readJSON(w, r, &input) != nil {
		http.Error(w, "请求无效", 400)
		return
	}
	if input.Retry && len(batch.Failed) > 0 {
		texts := append([]string{}, batch.Failed...)
		batch = mediaBatch{Texts: texts, Speed: speed, StartAt: batch.RetryAt, PreviousReady: batch.PreviousReady + batch.Ready}
	} else {
		texts, err := service.batchTexts(r.Context(), collection, speed)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "卡片库不存在", 404)
			return
		}
		if err != nil {
			http.Error(w, "读取卡片库失败", 500)
			return
		}
		batch = mediaBatch{Texts: texts, Speed: speed}
	}
	if err := service.store.put("media_batches", id, batch); err != nil {
		http.Error(w, "保存批量任务失败", 500)
		return
	}
	writeJSON(w, 202, batch.status())
}

func (service *mediaService) batchTexts(ctx context.Context, collection, speed string) ([]string, error) {
	var group Collection
	if err := service.store.scope("@public").get("collections", collection, &group); err != nil {
		return nil, err
	}
	if group.Deleted {
		return nil, sql.ErrNoRows
	}
	rows, err := service.store.QueryContext(ctx, `SELECT body FROM user_records
		WHERE owner='@public' AND kind='cards' AND json_extract(body,'$.collectionId')=?
		AND coalesce(json_extract(body,'$.deleted'),0)=0 ORDER BY rowid`, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var texts []string
	seen := map[string]bool{}
	for rows.Next() {
		var body string
		var card Card
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &card); err != nil {
			return nil, err
		}
		for _, text := range cardRecordingTexts(card) {
			text = normalizedMediaText(text)
			if validMediaRequest(text, speed) && !seen[text] {
				seen[text] = true
				texts = append(texts, text)
			}
		}
	}
	return texts, rows.Err()
}

func (service *mediaService) advanceBatch(batch *mediaBatch) (bool, error) {
	if batch.StartAt > time.Now().Unix() {
		return false, nil
	}
	previous := batch.Next
	for range 64 {
		if batch.Next == len(batch.Texts) {
			break
		}
		text := batch.Texts[batch.Next]
		// 管理员批量走后台优先级（不消耗真实用户交互预算），owner 为批量专用账号、保留自身限额。
		media, err := service.resolveWithPriority(text, batch.Speed, true, batchMediaOwner, mediaBackground)
		if errors.Is(err, errMediaCapacity) {
			break
		}
		if err != nil {
			return batch.Next != previous, err
		}
		switch media.Status {
		case "ready":
			batch.Ready++
		case "failed", "interrupted":
			batch.Failed = append(batch.Failed, text)
			batch.RetryAt = max(batch.RetryAt, media.RetryAfter)
		default:
			return batch.Next != previous, nil
		}
		batch.Next++
	}
	return batch.Next != previous, nil
}

func (service *mediaService) advanceBatches(ctx context.Context) error {
	service.batchMu.Lock()
	defer service.batchMu.Unlock()
	rows, err := service.store.QueryContext(ctx, `SELECT id FROM media_batches
		WHERE json_extract(body,'$.Next') < json_array_length(json_extract(body,'$.Texts')) ORDER BY rowid`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		var batch mediaBatch
		if err := service.store.get("media_batches", id, &batch); err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		changed, err := service.advanceBatch(&batch)
		failures = errors.Join(failures, err)
		if changed {
			failures = errors.Join(failures, service.store.put("media_batches", id, batch))
		}
	}
	return failures
}

func (service *mediaService) runBatches(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := service.advanceBatches(ctx); err != nil && ctx.Err() == nil {
				log.Printf("Advance audio batches: %v", err)
			}
		}
	}
}
