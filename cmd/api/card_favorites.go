package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// 按学习档案维度的卡片收藏：同一档案内同一卡不重复；卡片已删除时收藏列表跳过该卡。
// 与每日设置不同，学生会话允许切换自己当前档案的收藏（studentModeAllowed 白名单 + 本文件归属校验）。
type cardFavoriteItem struct {
	CardID    string `json:"cardId"`
	CreatedAt string `json:"createdAt"`
}

type cardFavoriteToggleResult struct {
	CardID    string `json:"cardId"`
	Favorited bool   `json:"favorited"`
}

func (s *store) initCardFavorites() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS learner_card_favorites (
		owner_id TEXT NOT NULL, learner_id TEXT NOT NULL, card_id TEXT NOT NULL,
		created_at TEXT NOT NULL, PRIMARY KEY(owner_id, learner_id, card_id))`)
	return err
}

// loadOwnedCard 在事务内按家庭归属读取卡片：跨家庭或不存在返回 found=false，已删除同样视为不可用。
func loadOwnedCard(tx *sql.Tx, owner, cardID string) (Card, bool, error) {
	var body []byte
	err := tx.QueryRow(`SELECT body FROM user_records WHERE owner=? AND kind='cards' AND id=?`, owner, cardID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return Card{}, false, nil
	}
	if err != nil {
		return Card{}, false, err
	}
	var card Card
	if err := json.Unmarshal(body, &card); err != nil {
		return Card{}, false, err
	}
	if card.Deleted {
		return Card{}, false, nil
	}
	return card, true, nil
}

func (s *store) cardFavoriteRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/learners/{id}/favorites", func(w http.ResponseWriter, r *http.Request) {
		owner, learner, err := learnerArchiveIdentity(s, r)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		tx, err := s.BeginTx(r.Context(), nil)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		defer tx.Rollback()
		rows, err := tx.Query(`SELECT card_id,created_at FROM learner_card_favorites
			WHERE owner_id=? AND learner_id=? ORDER BY created_at ASC, card_id ASC`, owner, learner)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		type pending struct {
			cardID    string
			createdAt string
		}
		var pendingList []pending
		for rows.Next() {
			var item pending
			if err := rows.Scan(&item.cardID, &item.createdAt); err != nil {
				rows.Close()
				writePracticeError(w, err)
				return
			}
			pendingList = append(pendingList, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			writePracticeError(w, err)
			return
		}
		rows.Close()
		// 卡片已删除（或已不存在）的收藏跳过不返回，不清理原行：卡片恢复后收藏可重新可见。
		items := []cardFavoriteItem{}
		for _, entry := range pendingList {
			if _, found, err := loadOwnedCard(tx, owner, entry.cardID); err != nil {
				writePracticeError(w, err)
				return
			} else if !found {
				continue
			}
			items = append(items, cardFavoriteItem{CardID: entry.cardID, CreatedAt: entry.createdAt})
		}
		writeJSON(w, 200, map[string]any{"items": items})
	})

	mux.HandleFunc("POST /api/learners/{id}/favorites/toggle", func(w http.ResponseWriter, r *http.Request) {
		owner, learner, err := learnerArchiveIdentity(s, r)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		var input struct {
			CardID string `json:"cardId"`
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "卡片收藏参数格式无效", 400)
			return
		}
		cardID := strings.TrimSpace(input.CardID)
		if cardID == "" {
			http.Error(w, "卡片收藏参数格式无效", 400)
			return
		}
		s.writerMutex().Lock()
		defer s.writerMutex().Unlock()
		tx, err := s.BeginTx(r.Context(), nil)
		if err != nil {
			http.Error(w, "切换卡片收藏失败", 500)
			return
		}
		defer tx.Rollback()
		// 卡必须存在且属于该家庭（已删除视为不存在）：跨家庭卡不命中同一 404，不泄漏其存在性。
		if _, found, err := loadOwnedCard(tx, owner, cardID); err != nil {
			http.Error(w, "切换卡片收藏失败", 500)
			return
		} else if !found {
			writePracticeError(w, practiceIssue{404, "卡片不存在"})
			return
		}
		var existing int
		err = tx.QueryRow(`SELECT 1 FROM learner_card_favorites WHERE owner_id=? AND learner_id=? AND card_id=?`,
			owner, learner, cardID).Scan(&existing)
		favorited := false
		if errors.Is(err, sql.ErrNoRows) {
			now := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := tx.Exec(`INSERT INTO learner_card_favorites(owner_id,learner_id,card_id,created_at) VALUES(?,?,?,?)`,
				owner, learner, cardID, now); err != nil {
				http.Error(w, "切换卡片收藏失败", 500)
				return
			}
			favorited = true
		} else if err != nil {
			http.Error(w, "切换卡片收藏失败", 500)
			return
		} else {
			if _, err := tx.Exec(`DELETE FROM learner_card_favorites WHERE owner_id=? AND learner_id=? AND card_id=?`,
				owner, learner, cardID); err != nil {
				http.Error(w, "切换卡片收藏失败", 500)
				return
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "切换卡片收藏失败", 500)
			return
		}
		writeJSON(w, 200, cardFavoriteToggleResult{CardID: cardID, Favorited: favorited})
	})
}
