package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	maxCollectionLabels      = 8
	maxCollectionLabelLength = 24
)

// normalizeCollectionLabel 规范化单个卡片库标签：去除首尾空白并将内部连续空白折叠为单个空格。
func normalizeCollectionLabel(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

// normalizeAndValidateCollectionLabels 归一化、去重并校验卡片库标签。
// 注意：当 *labels 为 nil（请求未传该字段）时保持 nil，以区分“缺省保留旧值”与“显式传入 [] 清空”。
func normalizeAndValidateCollectionLabels(labels *[]string) error {
	if *labels == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(*labels))
	normalized := make([]string, 0, len(*labels))
	for _, raw := range *labels {
		item := normalizeCollectionLabel(raw)
		if item == "" {
			continue
		}
		if len([]rune(item)) > maxCollectionLabelLength {
			return errors.New("卡片库标签最多 8 个，每个不超过 24 字")
		}
		key := strings.ToLower(item)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, item)
		if len(normalized) > maxCollectionLabels {
			return errors.New("卡片库标签最多 8 个，每个不超过 24 字")
		}
	}
	*labels = normalized
	return nil
}

// resolveCollectionLabels preserves existing labels when older clients omit the
// field. An explicit empty array clears it.
func resolveCollectionLabels(c *Collection, previous Collection) {
	if c.Labels == nil {
		c.Labels = previous.Labels
	}
	cleanEmptyCollectionLabels(c)
}

// cleanEmptyCollectionLabels 用于备份恢复等无需合并旧值的写入路径，将空切片归为 nil。
func cleanEmptyCollectionLabels(c *Collection) {
	if len(c.Labels) == 0 {
		c.Labels = nil
	}
}

func (s *store) addPublicCollectionLabels(w http.ResponseWriter, r *http.Request) {
	actor, ok := auditActorFromRequest(r)
	if !ok || actor.Type != "platform" {
		http.Error(w, "需要平台管理员权限", http.StatusForbidden)
		return
	}
	var input struct {
		CollectionIDs []string `json:"collectionIds"`
		Labels        []string `json:"labels"`
	}
	if readLimitedJSON(w, r, &input, 1<<20) != nil || len(input.CollectionIDs) == 0 ||
		normalizeAndValidateCollectionLabels(&input.Labels) != nil || len(input.Labels) == 0 {
		http.Error(w, "请选择卡片库并添加有效标签", http.StatusBadRequest)
		return
	}

	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	tx, err := s.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "批量添加标签失败", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	seen := make(map[string]bool, len(input.CollectionIDs))
	for _, id := range input.CollectionIDs {
		if id == "" || len(id) > 100 {
			http.Error(w, "卡片库编号无效", http.StatusBadRequest)
			return
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		var previous Collection
		err := readRecord(tx, s.owner, "collections", id, &previous)
		if errors.Is(err, sql.ErrNoRows) || previous.Archived || previous.Deleted {
			http.Error(w, "所选卡片库已不可用，请刷新后重试", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, "批量添加标签失败", http.StatusInternalServerError)
			return
		}

		current := previous
		current.Labels = append(append([]string(nil), previous.Labels...), input.Labels...)
		if err := normalizeAndValidateCollectionLabels(&current.Labels); err != nil {
			http.Error(w, fmt.Sprintf("“%s”追加后会超过标签上限", current.Name), http.StatusBadRequest)
			return
		}
		entry, changed := buildCollectionAuditEntry(actor, s.owner, previous, true, current, 0)
		if !changed {
			continue
		}
		if s.putTx(tx, "collections", id, current) != nil || insertAuditLogTx(tx, entry) != nil {
			http.Error(w, "批量添加标签失败", http.StatusInternalServerError)
			return
		}
	}
	if tx.Commit() != nil {
		http.Error(w, "批量添加标签失败", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
