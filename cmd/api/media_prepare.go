package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"
)

const defaultPrepareInterval = 10 * time.Second
const preparationSources = `
FROM user_records c
LEFT JOIN user_records g ON c.owner='@public' AND g.owner=c.owner AND g.kind='collections'
    AND g.id=json_extract(c.body,'$.collectionId')
WHERE c.kind='cards' AND coalesce(json_extract(c.body,'$.deleted'),0)=0
    AND (c.owner<>'@public' OR (
        json_extract(g.body,'$.published')=1 AND coalesce(json_extract(g.body,'$.archived'),0)=0
        AND coalesce(json_extract(g.body,'$.deleted'),0)=0))`

var recordingWords = regexp.MustCompile(`[A-Za-z]+(?:['’][A-Za-z]+)*`)

func cardRecordingTexts(card Card) []string {
	splitText := card.Example
	if card.Type == "sentence" {
		splitText = card.Word
	}
	return append([]string{card.Word, card.Example}, recordingWords.FindAllString(splitText, -1)...)
}

type preparationCandidate struct {
	owner      string
	text       string
	rowID      int64
	sourceBody string
}

type preparationScan struct {
	after   int64
	pending []preparationCandidate
}

func (service *mediaService) engineReady(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	probe, err := http.NewRequestWithContext(ctx, http.MethodGet, service.engineURL+"/health", nil)
	if err != nil {
		return false
	}
	response, err := service.client.Do(probe)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK
}

func (service *mediaService) scanPreparation(ctx context.Context, scan *preparationScan) error {
	rows, err := service.store.QueryContext(ctx, "SELECT c.rowid,c.owner,c.body"+preparationSources+" AND c.rowid>? ORDER BY c.rowid LIMIT 32", scan.after)
	if err != nil {
		return err
	}
	defer rows.Close()
	var after int64
	var candidates []preparationCandidate
	seen := map[[2]string]bool{}
	for rows.Next() {
		var owner, body string
		if err := rows.Scan(&after, &owner, &body); err != nil {
			return err
		}
		var card Card
		if err := json.Unmarshal([]byte(body), &card); err != nil {
			return err
		}
		for _, text := range cardRecordingTexts(card) {
			text = normalizedMediaText(text)
			key := [2]string{owner, text}
			if validMediaRequest(text, "normal") && !seen[key] {
				seen[key] = true
				candidates = append(candidates, preparationCandidate{owner: owner, text: text, rowID: after, sourceBody: body})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	scan.after, scan.pending = after, candidates
	return nil
}

func (service *mediaService) prepareNext(ctx context.Context, scan *preparationScan) error {
	// 后台 tick 仅当交互队列为空且无后台 outstanding（queued/generating）时生成一项。
	service.mu.Lock()
	blocked := service.queue.interactiveLen() > 0 || service.backgroundOutstandingLocked() > 0
	service.mu.Unlock()
	if blocked || !service.engineReady(ctx) {
		return nil
	}
	if len(scan.pending) == 0 {
		if err := service.scanPreparation(ctx, scan); err != nil {
			return err
		}
	}
	for range min(len(scan.pending), 64) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		service.mu.Lock()
		if service.queue.interactiveLen() > 0 || service.backgroundOutstandingLocked() > 0 {
			service.mu.Unlock()
			break
		}
		candidate := scan.pending[0]
		err := service.prepareCandidateLocked(ctx, candidate)
		service.mu.Unlock()
		if errors.Is(err, errMediaCapacity) {
			// 后台限额/队列满：不消费该候选，保留在队首等下一 tick 窗口恢复后重试。
			break
		}
		if err != nil {
			return err
		}
		scan.pending = scan.pending[1:]
	}
	return nil
}

func (service *mediaService) prepareCandidateLocked(ctx context.Context, candidate preparationCandidate) error {
	const speed = "normal"
	// A scan can span multiple ticks. Confirm the source is still eligible.
	var exists int
	err := service.store.QueryRowContext(ctx, "SELECT 1"+preparationSources+" AND c.rowid=? AND c.owner=? AND c.body=?",
		candidate.rowID, candidate.owner, candidate.sourceBody).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if candidate.owner != "@public" {
		if _, exists, err := service.override(candidate.owner, candidate.text, speed); err != nil || exists {
			return err
		}
	}
	// 后台优先级 + 候选人真实 owner 独立预算（不得用空 owner 绕过限流）。
	if candidate.owner == "" {
		return nil
	}
	media, err := service.resolveWithPriorityLocked(candidate.text, speed, true, candidate.owner, mediaBackground)
	if errors.Is(err, errMediaCapacity) {
		return err
	}
	if err != nil || candidate.owner == "@public" {
		return err
	}
	return service.grantUser(candidate.owner, media.ID)
}
