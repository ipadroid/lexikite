package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// R13 第三步：增量同步协议 v2（迁移 0006 三表）。
//
// 变更产生收敛点：所有旧写路径经少数辅助函数落 user_records，本文件提供同事务的
// recordSyncChangeTx/recordSyncDeleteTx，在业务行写入同一事务内递增 record_versions
// 并追加 sync_changes。收敛点清单（见各调用点）：
//   - store.put（owner 路径走事务）/ store.putTx（store.go）
//   - store.putUserRecordTx（course_catalog.go；含 courses/course_sections）
//   - putOwnerRecordTx（public_catalog.go 复制家庭教材/册次）；store.writeCollectionTx（同上 collections）
//   - account_data.go 的 restoreUser insert 辅助、复制公共卡片库的直接 INSERT、
//     deleteCollectionTx（卡片库软删 + 卡片解绑逐条发事件）
//   - import.go commitImportPlanTx 的 insert 辅助与卡片 UPDATE
//   - backup_v2.go insertRecord 辅助（attempts 仍走 insertAttemptTx）
//   - insertAttemptTx（attempts_v2.go）：仅“本次新增”时记一次，幂等重放/自愈不重复记
//
// 无租户（owner=""）与平台公共目录（owner="@public"）不发家庭同步事件。
// 小尾巴二：kind 集合扩大到 courses/course_sections（与 user_records 的 kind 字面量
// 一致），变更产生、changes 端点、mutations 三者共用同一集合。
// 生产代码中不存在对 user_records 的硬 DELETE（仅 sync_revisions 触发器定义）；
// 唯一硬删除入口是 mutations 的 op=delete 无 body 路径，产生 tombstone。

// syncV2ChangeItem 为 changes 端点的单条变更项（字段与 JSON tag 沿用既有线协议；
// 此前误定义于 sync_v2_test.go，生产构建不可见——go test 因同包纳入测试文件而掩盖，
// 现移入本文件并删除测试侧重复定义）。
type syncV2ChangeItem struct {
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	ID        string          `json:"id"`
	LearnerID string          `json:"learnerId"`
	Version   int64           `json:"version"`
	Op        string          `json:"op"`
	Body      json.RawMessage `json:"body"`
}

func isSyncV2Kind(kind string) bool {
	switch kind {
	case "cards", "collections", "attempts", "courses", "course_sections":
		return true
	}
	return false
}

// --- 变更日志保留（小尾巴二） ---

// syncRetentionDaysFromEnv 解析 WORDY_SYNC_RETENTION_DAYS：未设置/非法/负数回退默认 90，
// 0 表示禁用保留清理（启动不删、changes 不做下界判定）。
func syncRetentionDaysFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("WORDY_SYNC_RETENTION_DAYS"))
	if raw == "" {
		return 90
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 90
	}
	return n
}

// syncRetentionCutoff 为保留下界时间：早于该时刻的 sync_changes/sync_receipts 可被清理。
func syncRetentionCutoff(now time.Time, days int) time.Time {
	return now.UTC().Add(-time.Duration(days) * 24 * time.Hour)
}

// cleanupExpiredSyncLogs 小批循环删除过期的 sync_changes 与 sync_receipts：每批
// 独立短事务，避免长事务锁住单连接写池。record_versions 与业务行从不删除。
// days<=0 时禁用（不删任何行）。返回两表实际删除行数。
func cleanupExpiredSyncLogs(ctx context.Context, db *sql.DB, days int, now time.Time, batchSize int) (int64, int64, error) {
	if days <= 0 {
		return 0, 0, nil
	}
	if db == nil {
		return 0, 0, errors.New("sync retention cleanup: nil db")
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	cutoff := syncRetentionCutoff(now, days).Format(time.RFC3339Nano)
	deleteBatches := func(table string) (int64, error) {
		var total int64
		for {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return total, err
			}
			res, err := tx.ExecContext(ctx,
				fmt.Sprintf("DELETE FROM %s WHERE rowid IN (SELECT rowid FROM %s WHERE created_at < ? ORDER BY rowid ASC LIMIT ?)", table, table),
				cutoff, batchSize)
			if err != nil {
				_ = tx.Rollback()
				return total, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				_ = tx.Rollback()
				return total, err
			}
			if err := tx.Commit(); err != nil {
				return total, err
			}
			total += n
			if n < int64(batchSize) {
				return total, nil
			}
		}
	}
	deletedChanges, err := deleteBatches("sync_changes")
	if err != nil {
		return deletedChanges, 0, err
	}
	deletedReceipts, err := deleteBatches("sync_receipts")
	if err != nil {
		return deletedChanges, deletedReceipts, err
	}
	return deletedChanges, deletedReceipts, nil
}

func syncNoSuchTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

func syncBodyDeleted(body []byte) bool {
	var probe struct {
		Deleted bool `json:"deleted"`
	}
	return json.Unmarshal(body, &probe) == nil && probe.Deleted
}

func syncLearnerIDFromBody(kind string, body []byte) string {
	if kind != "attempts" {
		return ""
	}
	var attempt Attempt
	if json.Unmarshal(body, &attempt) != nil {
		return ""
	}
	return strings.TrimSpace(attempt.LearnerID)
}

// recordSyncChangeTx 在调用方事务内为一条已写入（或即将由调用方写入同事务）的记录
// 递增版本并追加变更日志。body 为落库 JSON；卡片/卡片库 body.deleted=true 时 op=delete
// （tombstone 软删），其余为 upsert。返回（新版本, op, error）。
// 直接构造 store 的旧测试库可能未跑迁移（无三表）：此时跳过（return 0,"",nil），
// 不改变既有写路径行为；正式 openStore 必经迁移 0006。
func recordSyncChangeTx(ctx context.Context, tx *sql.Tx, owner, kind, id string, body []byte, learnerID string) (int64, string, error) {
	if owner == "" || owner == "@public" || !isSyncV2Kind(kind) || id == "" {
		return 0, "", nil
	}
	op := "upsert"
	deleted := 0
	if kind != "attempts" && syncBodyDeleted(body) {
		op = "delete"
		deleted = 1
	}
	if kind != "attempts" {
		learnerID = ""
	} else if strings.TrimSpace(learnerID) == "" {
		learnerID = syncLearnerIDFromBody(kind, body)
	}
	var version int64
	err := tx.QueryRowContext(ctx, `INSERT INTO record_versions(owner,kind,id,version,deleted) VALUES(?,?,?,?,?)
		ON CONFLICT(owner,kind,id) DO UPDATE SET version=version+1, deleted=excluded.deleted
		RETURNING version`, owner, kind, id, 1, deleted).Scan(&version)
	if err != nil {
		if syncNoSuchTable(err) {
			return 0, "", nil
		}
		return 0, "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_changes(owner,kind,id,learner_id,version,op,body,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, owner, kind, id, learnerID, version, op, string(body),
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		if syncNoSuchTable(err) {
			return 0, "", nil
		}
		return 0, "", err
	}
	return version, op, nil
}

// recordSyncDeleteTx 为硬删除产生 tombstone（op=delete、body 空、deleted=1）。
func recordSyncDeleteTx(ctx context.Context, tx *sql.Tx, owner, kind, id string) (int64, error) {
	if owner == "" || owner == "@public" || !isSyncV2Kind(kind) || id == "" {
		return 0, nil
	}
	var version int64
	err := tx.QueryRowContext(ctx, `INSERT INTO record_versions(owner,kind,id,version,deleted) VALUES(?,?,?,?,1)
		ON CONFLICT(owner,kind,id) DO UPDATE SET version=version+1, deleted=1
		RETURNING version`, owner, kind, id, 1).Scan(&version)
	if err != nil {
		if syncNoSuchTable(err) {
			return 0, nil
		}
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_changes(owner,kind,id,learner_id,version,op,body,created_at)
		VALUES(?,?,?,'',?,'delete','',?)`, owner, kind, id, version,
		time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		if syncNoSuchTable(err) {
			return 0, nil
		}
		return 0, err
	}
	return version, nil
}

func getRecordVersionTx(ctx context.Context, tx *sql.Tx, owner, kind, id string) (version int64, deleted bool, exists bool, err error) {
	var deletedInt int
	err = tx.QueryRowContext(ctx, "SELECT version,deleted FROM record_versions WHERE owner=? AND kind=? AND id=?", owner, kind, id).
		Scan(&version, &deletedInt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, err
	}
	return version, deletedInt != 0, true, nil
}

func getRecordBodyTx(ctx context.Context, tx *sql.Tx, owner, kind, id string) (string, bool, error) {
	var body string
	err := tx.QueryRowContext(ctx, "SELECT body FROM user_records WHERE owner=? AND kind=? AND id=?", owner, kind, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return body, true, nil
}

// --- cursor：opaque、与 scope（owner+mode+learner+协议版本）绑定 ---

type syncCursorPayload struct {
	V       int    `json:"v"`
	Owner   string `json:"owner"`
	Mode    string `json:"mode"`
	Learner string `json:"learner"`
	Seq     int64  `json:"seq"`
}

const syncProtocolVersion = 2

func encodeSyncCursor(scope syncCursorPayload) string {
	scope.V = syncProtocolVersion
	raw, _ := json.Marshal(scope)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSyncCursor(token string) (syncCursorPayload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(token)
		if err != nil {
			return syncCursorPayload{}, err
		}
	}
	var payload syncCursorPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return payload, err
	}
	if payload.V != syncProtocolVersion || payload.Owner == "" || payload.Seq < 0 {
		return payload, errors.New("invalid sync cursor")
	}
	return payload, nil
}

func syncScopeForRequest(r *http.Request, scoped *store) (syncCursorPayload, *User, error) {
	u := currentUser(r)
	if u == nil {
		return syncCursorPayload{}, nil, errors.New("请先登录")
	}
	mode := normalizeSessionMode(u.SessionMode)
	learner := strings.TrimSpace(u.ActiveLearnerID)
	if mode == sessionModeStudent && learner == "" {
		active, err := scoped.resolveActiveLearner(u)
		if err != nil {
			return syncCursorPayload{}, u, err
		}
		learner = active.ID
	}
	return syncCursorPayload{V: syncProtocolVersion, Owner: u.ID, Mode: mode, Learner: learner}, u, nil
}

func syncMaxSeqTx(ctx context.Context, querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, owner string) (int64, error) {
	var watermark int64
	err := querier.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq),0) FROM sync_changes WHERE owner=?", owner).Scan(&watermark)
	return watermark, err
}

// --- 端点 ---

type syncMutation struct {
	MutationID  string          `json:"mutationId"`
	Kind        string          `json:"kind"`
	ID          string          `json:"id"`
	BaseVersion int64           `json:"baseVersion"`
	Op          string          `json:"op"`
	Body        json.RawMessage `json:"body"`
	// owner/learnerId 等归属字段不解码、不信任：归属只认服务端会话。
}

type syncMutationResult struct {
	MutationID    string          `json:"mutationId"`
	Kind          string          `json:"kind"`
	ID            string          `json:"id"`
	Status        string          `json:"status"` // ok|conflict|invalid|forbidden|rejected
	Version       int64           `json:"version,omitempty"`
	ServerVersion int64           `json:"serverVersion,omitempty"`
	ServerRecord  json.RawMessage `json:"serverRecord,omitempty"`
	Record        json.RawMessage `json:"record,omitempty"`
	Op            string          `json:"op,omitempty"`
	Message       string          `json:"message,omitempty"`
}

func (database *store) syncV2Routes(mux *http.ServeMux) {
	if database.owner == "@public" {
		return
	}
	mux.HandleFunc("GET /api/sync/v2/meta", func(w http.ResponseWriter, r *http.Request) {
		scoped := database.forRequest(r)
		scope, _, err := syncScopeForRequest(r, scoped)
		if err != nil {
			if currentUser(r) == nil {
				http.Error(w, "请先登录", 401)
				return
			}
			http.Error(w, "无法读取同步状态", 500)
			return
		}
		watermark, err := syncMaxSeqTx(r.Context(), scoped.reader(), scope.Owner)
		if err != nil {
			if syncNoSuchTable(err) {
				http.Error(w, "同步 v2 不可用", 404)
				return
			}
			http.Error(w, "无法读取同步状态", 500)
			return
		}
		scope.Seq = watermark
		writeJSON(w, 200, map[string]any{
			"watermark":       watermark,
			"cursor":          encodeSyncCursor(scope),
			"protocolVersion": syncProtocolVersion,
		})
	})

	mux.HandleFunc("GET /api/sync/v2/changes", func(w http.ResponseWriter, r *http.Request) {
		scoped := database.forRequest(r)
		scope, _, err := syncScopeForRequest(r, scoped)
		if err != nil {
			if currentUser(r) == nil {
				http.Error(w, "请先登录", 401)
				return
			}
			http.Error(w, "无法读取同步变更", 500)
			return
		}
		q := r.URL.Query()
		limit := 500
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, convErr := strconv.Atoi(raw)
			if convErr != nil || n < 1 {
				http.Error(w, "同步分页参数无效", 400)
				return
			}
			limit = n
			if limit > 500 {
				limit = 500
			}
		}
		var seq int64
		if raw := strings.TrimSpace(q.Get("since")); raw != "" {
			if n, convErr := strconv.ParseInt(raw, 10, 64); convErr == nil {
				if n < 0 {
					http.Error(w, "RESET_REQUIRED", 410)
					return
				}
				seq = n
			} else {
				payload, decErr := decodeSyncCursor(raw)
				if decErr != nil || payload.Owner != scope.Owner || payload.Mode != scope.Mode || payload.Learner != scope.Learner {
					http.Error(w, "RESET_REQUIRED", 410)
					return
				}
				seq = payload.Seq
			}
		}
		tx, err := scoped.reader().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			http.Error(w, "无法读取同步变更", 500)
			return
		}
		defer tx.Rollback()
		watermark, err := syncMaxSeqTx(r.Context(), tx, scope.Owner)
		if err != nil {
			if syncNoSuchTable(err) {
				http.Error(w, "同步 v2 不可用", 404)
				return
			}
			http.Error(w, "无法读取同步变更", 500)
			return
		}
		// cursor 超前于服务端水位（过期/异库）→ 410 要求重置。
		if seq > watermark {
			http.Error(w, "RESET_REQUIRED", 410)
			return
		}
		// 保留下界判定（小尾巴二）：since=0 豁免（仍可拉保留区间内全部）；
		// 其余游标若落在保留区间下界之外（其后的变更可能已被清理）→ 同一形态 410。
		// 下界以时间为准（created_at >= cutoff 的最小 seq），故物理清理尚未执行
		// （下次启动才删）时界外游标同样被拒；无保留行时下界取 watermark+1。
		if seq != 0 {
			if days := syncRetentionDaysFromEnv(); days > 0 {
				cutoff := syncRetentionCutoff(time.Now().UTC(), days).Format(time.RFC3339Nano)
				var minRetained sql.NullInt64
				if err := tx.QueryRowContext(r.Context(),
					"SELECT MIN(seq) FROM sync_changes WHERE owner=? AND created_at>=?",
					scope.Owner, cutoff).Scan(&minRetained); err != nil {
					http.Error(w, "无法读取同步变更", 500)
					return
				}
				lowerBound := watermark + 1
				if minRetained.Valid {
					lowerBound = minRetained.Int64
				}
				if seq < lowerBound-1 {
					http.Error(w, "RESET_REQUIRED", 410)
					return
				}
			}
		}
		var filter string
		var args []any
		if scope.Mode == sessionModeStudent {
			// courses/course_sections 与 cards/collections 同为家庭共享内容，学生可见；
			// attempts 仍仅本人（learner_id 过滤）。
			filter = "AND (kind IN ('cards','collections','courses','course_sections') OR (kind='attempts' AND learner_id=?))"
			args = []any{scope.Owner, seq, scope.Learner}
		} else {
			args = []any{scope.Owner, seq}
		}
		rows, err := tx.QueryContext(r.Context(), `SELECT seq,kind,id,learner_id,version,op,body FROM sync_changes
			WHERE owner=? AND seq>? `+filter+` ORDER BY seq ASC LIMIT ?`, append(args, limit+1)...)
		if err != nil {
			http.Error(w, "无法读取同步变更", 500)
			return
		}
		type row struct {
			item syncV2ChangeItem
			body string
		}
		var fetched []row
		for rows.Next() {
			var item syncV2ChangeItem
			var body string
			if scanErr := rows.Scan(&item.Seq, &item.Kind, &item.ID, &item.LearnerID, &item.Version, &item.Op, &body); scanErr != nil {
				rows.Close()
				http.Error(w, "无法读取同步变更", 500)
				return
			}
			fetched = append(fetched, row{item: item, body: body})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			http.Error(w, "无法读取同步变更", 500)
			return
		}
		rows.Close()
		hasMore := len(fetched) > limit
		if hasMore {
			fetched = fetched[:limit]
		}
		nextSeq := watermark
		items := []syncV2ChangeItem{}
		for _, f := range fetched {
			item := f.item
			if f.body != "" {
				item.Body = json.RawMessage(f.body)
			}
			items = append(items, item)
			nextSeq = item.Seq
		}
		if hasMore {
			nextSeq = fetched[len(fetched)-1].item.Seq
		}
		_ = tx.Commit()
		nextScope := scope
		nextScope.Seq = nextSeq
		writeJSON(w, 200, map[string]any{
			"items":      items,
			"nextCursor": encodeSyncCursor(nextScope),
			"hasMore":    hasMore,
			"watermark":  watermark,
		})
	})

	mux.HandleFunc("POST /api/sync/v2/mutations", func(w http.ResponseWriter, r *http.Request) {
		scoped := database.forRequest(r)
		u := currentUser(r)
		if u == nil {
			http.Error(w, "请先登录", 401)
			return
		}
		scope, _, err := syncScopeForRequest(r, scoped)
		if err != nil {
			http.Error(w, "无法同步", 500)
			return
		}
		var input struct {
			Mutations []syncMutation `json:"mutations"`
		}
		if err := readLimitedJSON(w, r, &input, 4<<20); err != nil {
			http.Error(w, "同步数据无效", 400)
			return
		}
		if len(input.Mutations) == 0 || len(input.Mutations) > 100 {
			http.Error(w, "同步批次须为 1-100 条", 400)
			return
		}
		scoped.writerMutex().Lock()
		defer scoped.writerMutex().Unlock()
		results := make([]syncMutationResult, 0, len(input.Mutations))
		for _, mut := range input.Mutations {
			result, fatal := processSyncMutation(r.Context(), scoped, u, scope, mut)
			if fatal != nil {
				http.Error(w, "同步失败，请重试同一批次", 500)
				return
			}
			results = append(results, result)
		}
		writeJSON(w, 200, map[string]any{"results": results})
	})
}

// syncMutationDigest 覆盖 kind/id/op 与规范化 body（不含 baseVersion：冲突重定基后
// 同内容重试须能以新 baseVersion 用同一 mutationId 重新求值；已成功回执的异内容重放拒绝）。
func syncMutationDigest(mut syncMutation) string {
	op := mut.Op
	if op == "" {
		op = "upsert"
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", mut.Kind, mut.ID, op)
	h.Write(canonicalSyncJSON(mut.Body))
	return hex.EncodeToString(h.Sum(nil))
}

func canonicalSyncJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 || string(raw) == "null" {
		return []byte("null")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return raw
	}
	out, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return out
}

func syncResultBase(mut syncMutation) syncMutationResult {
	return syncMutationResult{MutationID: mut.MutationID, Kind: mut.Kind, ID: mut.ID}
}

func insertSyncReceiptTx(ctx context.Context, tx *sql.Tx, owner, mutationID, digest string, result syncMutationResult) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO sync_receipts(owner,mutation_id,digest,result,created_at) VALUES(?,?,?,?,?)",
		owner, mutationID, digest, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func hasSyncBody(mut syncMutation) bool {
	return len(mut.Body) > 0 && string(mut.Body) != "null"
}

// processSyncMutation 处理单条 mutation（独立状态、独立事务）。
// fatal 非 nil 表示基础设施错误：整批以 500 返回，已提交条目的回执可供幂等重试。
func processSyncMutation(ctx context.Context, scoped *store, u *User, scope syncCursorPayload, mut syncMutation) (syncMutationResult, error) {
	res := syncResultBase(mut)
	mut.MutationID = strings.TrimSpace(mut.MutationID)
	mut.Kind = strings.TrimSpace(mut.Kind)
	mut.ID = strings.TrimSpace(mut.ID)
	res.MutationID, res.Kind, res.ID = mut.MutationID, mut.Kind, mut.ID
	op := strings.TrimSpace(mut.Op)
	if op == "" {
		op = "upsert"
	}
	mut.Op = op
	if mut.MutationID == "" || len(mut.MutationID) > 200 {
		res.Status = "invalid"
		res.Message = "mutationId 无效"
		return res, nil
	}
	if !isSyncV2Kind(mut.Kind) {
		res.Status = "invalid"
		res.Message = "同步类型无效"
		return res, nil
	}
	if mut.ID == "" || len(mut.ID) > 100 {
		res.Status = "invalid"
		res.Message = "记录 ID 无效"
		return res, nil
	}
	if op != "upsert" && op != "delete" {
		res.Status = "invalid"
		res.Message = "同步操作无效"
		return res, nil
	}
	if len(mut.Body) > 256<<10 {
		res.Status = "invalid"
		res.Message = "同步记录过大"
		return res, nil
	}
	owner := u.ID
	digest := syncMutationDigest(mut)

	// 回执重放：同 mutationId + 同 digest 返回已存结果；异 digest 拒绝（不覆盖回执）。
	{
		tx, err := scoped.BeginTx(ctx, nil)
		if err != nil {
			return res, err
		}
		var storedDigest, storedResult string
		err = tx.QueryRowContext(ctx, "SELECT digest,result FROM sync_receipts WHERE owner=? AND mutation_id=?", owner, mut.MutationID).
			Scan(&storedDigest, &storedResult)
		_ = tx.Rollback()
		if err == nil {
			if storedDigest != digest {
				res.Status = "rejected"
				res.Message = "该 mutationId 已用于不同内容，拒绝重放"
				return res, nil
			}
			var stored syncMutationResult
			if jsonErr := json.Unmarshal([]byte(storedResult), &stored); jsonErr == nil {
				return stored, nil
			}
			return res, errors.New("sync receipt unreadable")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}
	}

	isStudent := scope.Mode == sessionModeStudent
	studentLearner := scope.Learner

	switch mut.Kind {
	case "attempts":
		return processAttemptMutation(ctx, scoped, owner, studentLearner, isStudent, mut, digest)
	case "cards":
		if isStudent {
			res.Status = "forbidden"
			res.Message = "当前为学习模式，仅可同步本人答题记录"
			return res, nil
		}
		return processCardMutation(ctx, scoped, owner, mut, digest)
	case "courses", "course_sections":
		// 课程/册次为家庭共享内容：学生仅可见（changes），写路径与卡片/卡片库同口径拒学生模式。
		if isStudent {
			res.Status = "forbidden"
			res.Message = "当前为学习模式，仅可同步本人答题记录"
			return res, nil
		}
		if mut.Kind == "courses" {
			return processCourseMutation(ctx, scoped, owner, mut, digest)
		}
		return processCourseSectionMutation(ctx, scoped, owner, mut, digest)
	default: // collections
		if isStudent {
			res.Status = "forbidden"
			res.Message = "当前为学习模式，仅可同步本人答题记录"
			return res, nil
		}
		return processCollectionMutation(ctx, scoped, owner, mut, digest)
	}
}

func processAttemptMutation(ctx context.Context, scoped *store, owner, studentLearner string, isStudent bool, mut syncMutation, digest string) (syncMutationResult, error) {
	res := syncResultBase(mut)
	if mut.Op == "delete" {
		res.Status = "invalid"
		res.Message = "答题记录不可删除"
		return res, nil
	}
	if !hasSyncBody(mut) {
		res.Status = "invalid"
		res.Message = "答题记录缺少内容"
		return res, nil
	}
	var att Attempt
	if err := json.Unmarshal(mut.Body, &att); err != nil {
		res.Status = "invalid"
		res.Message = "答题记录无效"
		return res, nil
	}
	if att.ID != "" && att.ID != mut.ID {
		res.Status = "invalid"
		res.Message = "答题记录 ID 与 mutation 不一致"
		return res, nil
	}
	att.ID = mut.ID
	bodyLearner := strings.TrimSpace(att.LearnerID)
	if isStudent {
		if bodyLearner != "" && bodyLearner != studentLearner {
			res.Status = "forbidden"
			res.Message = "学生模式仅可同步本人学习档案的答题记录"
			return res, nil
		}
		att.LearnerID = studentLearner
	}
	if err := validateAttempt(att); err != nil {
		res.Status = "invalid"
		res.Message = err.Error()
		return res, nil
	}

	tx, err := scoped.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	var card Card
	if err := readRecord(tx, owner, "cards", att.CardID, &card); err != nil {
		res.Status = "invalid"
		res.Message = "卡片不存在"
		return res, nil
	}
	if err := validateAttemptCard(card, att); err != nil {
		res.Status = "invalid"
		res.Message = err.Error()
		return res, nil
	}
	version, err := normalizeGradingRuleVersion(att.RuleVersion)
	if err != nil {
		res.Status = "invalid"
		res.Message = err.Error()
		return res, nil
	}
	result, err := gradeVersion(card, att, version)
	if err != nil {
		res.Status = "invalid"
		res.Message = err.Error()
		return res, nil
	}
	att.Result = result
	att.RuleVersion = version
	// attempts 唯一权威写入仍是 insertAttemptTx（双写+投影+变更同事务），本端点不直写旧表。
	saved, _, err := insertAttemptTx(ctx, tx, owner, att)
	if err != nil {
		if errors.Is(err, errAttemptLearnerNotFound) {
			res.Status = "invalid"
			res.Message = "学习档案不存在或不属于当前家庭"
			return res, nil
		}
		if errors.Is(err, errAttemptConflict) {
			res.Status = "conflict"
			res.Message = "答题记录冲突：该记录已存在不同内容"
			res.ServerVersion = 1
			res.Version = 1
			if v, _, exists, vErr := getRecordVersionTx(ctx, tx, owner, "attempts", mut.ID); vErr == nil && exists {
				res.ServerVersion = v
				res.Version = v
			}
			if body, exists, bErr := getRecordBodyTx(ctx, tx, owner, "attempts", mut.ID); bErr == nil && exists {
				res.ServerRecord = json.RawMessage(body)
			} else if saved.ID != "" {
				if raw, mErr := json.Marshal(saved); mErr == nil {
					res.ServerRecord = raw
				}
			}
			return res, nil
		}
		return res, err
	}
	recVersion, _, exists, err := getRecordVersionTx(ctx, tx, owner, "attempts", mut.ID)
	if err != nil {
		return res, err
	}
	if !exists {
		recVersion = 1
	}
	res.Status = "ok"
	res.Op = "upsert"
	res.Version = recVersion
	res.ServerVersion = recVersion
	if body, found, bErr := getRecordBodyTx(ctx, tx, owner, "attempts", mut.ID); bErr == nil && found {
		res.Record = json.RawMessage(body)
	} else if raw, mErr := json.Marshal(saved); mErr == nil {
		res.Record = raw
	}
	if err := insertSyncReceiptTx(ctx, tx, owner, mut.MutationID, digest, res); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// casCheck 读取当前版本与记录体；不匹配时填冲突结果。effective 版本：无版本行以 0 计
// （迁移前存量记录与旧 pending 无版本起步均以 0 对齐，见前端协议说明）。
func casConflictResult(ctx context.Context, tx *sql.Tx, res syncMutationResult, owner, kind, id string, baseVersion int64) (syncMutationResult, bool, error) {
	currentVersion, _, versionExists, err := getRecordVersionTx(ctx, tx, owner, kind, id)
	if err != nil {
		return res, false, err
	}
	if !versionExists {
		currentVersion = 0
	}
	if baseVersion != currentVersion {
		res.Status = "conflict"
		res.Message = "记录已被其他设备更新"
		res.ServerVersion = currentVersion
		res.Version = currentVersion
		if body, exists, bErr := getRecordBodyTx(ctx, tx, owner, kind, id); bErr == nil && exists {
			res.ServerRecord = json.RawMessage(body)
		}
		return res, true, nil
	}
	return res, false, nil
}

func processCardMutation(ctx context.Context, scoped *store, owner string, mut syncMutation, digest string) (syncMutationResult, error) {
	res := syncResultBase(mut)
	var card Card
	hasBody := hasSyncBody(mut)
	if hasBody {
		if err := json.Unmarshal(mut.Body, &card); err != nil {
			res.Status = "invalid"
			res.Message = "卡片无效"
			return res, nil
		}
		if card.ID != "" && card.ID != mut.ID {
			res.Status = "invalid"
			res.Message = "卡片 ID 与 mutation 不一致"
			return res, nil
		}
		card.ID = mut.ID
		if mut.Op == "delete" {
			card.Deleted = true
		}
		if err := validateCard(&card); err != nil {
			res.Status = "invalid"
			res.Message = err.Error()
			return res, nil
		}
	} else if mut.Op != "delete" {
		res.Status = "invalid"
		res.Message = "卡片缺少内容"
		return res, nil
	}

	tx, err := scoped.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if conflictRes, isConflict, cErr := casConflictResult(ctx, tx, res, owner, "cards", mut.ID, mut.BaseVersion); cErr != nil {
		return res, cErr
	} else if isConflict {
		return conflictRes, nil
	}
	// 软删复活守卫与旧 POST /api/cards 一字对齐：已删卡非经 Restore 的改写不生效，改为冲突。
	if hasBody {
		if prevBody, exists, bErr := getRecordBodyTx(ctx, tx, owner, "cards", mut.ID); bErr == nil && exists {
			var prev Card
			if json.Unmarshal([]byte(prevBody), &prev) == nil && prev.Deleted && !card.Deleted && !card.Restore {
				res.Status = "conflict"
				res.Message = "卡片已删除"
				if v, _, vExists, _ := getRecordVersionTx(ctx, tx, owner, "cards", mut.ID); vExists {
					res.ServerVersion = v
					res.Version = v
				}
				res.ServerRecord = json.RawMessage(prevBody)
				return res, nil
			}
		} else if bErr != nil {
			return res, bErr
		}
		if card.CollectionID != "" {
			var collection Collection
			if err := readRecord(tx, owner, "collections", card.CollectionID, &collection); err != nil || collection.Archived {
				res.Status = "invalid"
				res.Message = "卡片库不存在或已归档"
				return res, nil
			}
			if collection.Deleted {
				card.CollectionID = ""
			}
		}
		card.Restore = false
	}
	var newVersion int64
	var newOp string
	if !hasBody {
		// op=delete 无 body：硬删除 + tombstone。
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_records WHERE owner=? AND kind='cards' AND id=?", owner, mut.ID); err != nil {
			return res, err
		}
		// 记录从未存在且 baseVersion=0 时无版本行可递增：仍产生 tombstone 版本 1，
		// 使其它设备能以删除事件收敛（误删不存在记录的代价仅一条日志）。
		v, err := recordSyncDeleteTx(ctx, tx, owner, "cards", mut.ID)
		if err != nil {
			return res, err
		}
		newVersion, newOp = v, "delete"
	} else {
		body, _ := json.Marshal(card)
		if _, err := tx.ExecContext(ctx, "INSERT INTO user_records(owner,kind,id,body) VALUES(?,'cards',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", owner, mut.ID, string(body)); err != nil {
			return res, err
		}
		v, op, err := recordSyncChangeTx(ctx, tx, owner, "cards", mut.ID, body, "")
		if err != nil {
			return res, err
		}
		newVersion, newOp = v, op
		res.Record = body
	}
	res.Status = "ok"
	res.Op = newOp
	res.Version = newVersion
	res.ServerVersion = newVersion
	if err := insertSyncReceiptTx(ctx, tx, owner, mut.MutationID, digest, res); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

func processCollectionMutation(ctx context.Context, scoped *store, owner string, mut syncMutation, digest string) (syncMutationResult, error) {
	res := syncResultBase(mut)
	var coll Collection
	hasBody := hasSyncBody(mut)
	if hasBody {
		if err := json.Unmarshal(mut.Body, &coll); err != nil {
			res.Status = "invalid"
			res.Message = "卡片库无效"
			return res, nil
		}
		if coll.ID != "" && coll.ID != mut.ID {
			res.Status = "invalid"
			res.Message = "卡片库 ID 与 mutation 不一致"
			return res, nil
		}
		coll.ID = mut.ID
		if mut.Op == "delete" {
			coll.Deleted = true
		}
		if err := validateCollection(&coll); err != nil {
			res.Status = "invalid"
			res.Message = err.Error()
			return res, nil
		}
	} else if mut.Op != "delete" {
		res.Status = "invalid"
		res.Message = "卡片库缺少内容"
		return res, nil
	}

	tx, err := scoped.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if conflictRes, isConflict, cErr := casConflictResult(ctx, tx, res, owner, "collections", mut.ID, mut.BaseVersion); cErr != nil {
		return res, cErr
	} else if isConflict {
		return conflictRes, nil
	}
	var newVersion int64
	var newOp string
	if hasBody {
		var prev Collection
		prevExists := false
		if prevBody, exists, bErr := getRecordBodyTx(ctx, tx, owner, "collections", mut.ID); bErr == nil && exists {
			if json.Unmarshal([]byte(prevBody), &prev) == nil {
				prevExists = true
				if prev.Deleted && !coll.Deleted && !coll.Restore {
					res.Status = "conflict"
					res.Message = "卡片库已删除"
					if v, _, vExists, _ := getRecordVersionTx(ctx, tx, owner, "collections", mut.ID); vExists {
						res.ServerVersion = v
						res.Version = v
					}
					res.ServerRecord = json.RawMessage(prevBody)
					return res, nil
				}
			}
		} else if bErr != nil {
			return res, bErr
		}
		resolveCollectionLabels(&coll, prev)
		_ = prevExists
		coll.Restore = false
		if !coll.Deleted && coll.CourseSectionID != "" {
			if _, err := scoped.verifyActiveCourseSectionTx(tx, coll.CourseSectionID); err != nil {
				res.Status = "invalid"
				res.Message = err.Error()
				return res, nil
			}
		}
		if coll.Deleted {
			// 与旧 POST /api/collections 删除语义一致：软删并解绑卡片（逐条发事件）。
			if _, err := scoped.deleteCollectionTx(tx, coll); err != nil {
				return res, err
			}
			v, _, _, err := getRecordVersionTx(ctx, tx, owner, "collections", mut.ID)
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, "delete"
		} else {
			body, _ := json.Marshal(coll)
			if _, err := tx.ExecContext(ctx, "INSERT INTO user_records(owner,kind,id,body) VALUES(?,'collections',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", owner, mut.ID, string(body)); err != nil {
				return res, err
			}
			v, op, err := recordSyncChangeTx(ctx, tx, owner, "collections", mut.ID, body, "")
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, op
		}
		res.Record, _ = json.Marshal(coll)
	} else {
		// op=delete 无 body：先解绑卡片，再硬删行并产生 tombstone。
		if _, err := detachCardsFromCollectionTx(ctx, tx, owner, mut.ID); err != nil {
			return res, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_records WHERE owner=? AND kind='collections' AND id=?", owner, mut.ID); err != nil {
			return res, err
		}
		v, err := recordSyncDeleteTx(ctx, tx, owner, "collections", mut.ID)
		if err != nil {
			return res, err
		}
		newVersion, newOp = v, "delete"
	}
	res.Status = "ok"
	res.Op = newOp
	res.Version = newVersion
	res.ServerVersion = newVersion
	if err := insertSyncReceiptTx(ctx, tx, owner, mut.MutationID, digest, res); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// processCourseMutation 处理 courses 的 upsert/delete（CAS 与回执语义同卡片/卡片库，
// 归属只认会话 owner）。带 body 的 delete 沿用旧 POST /api/courses 删除语义：
// deleteCourseTx 级联软删册次并解除卡片库挂接（同事务逐条发变更）；
// 无 body 的 delete 为硬删除行 + tombstone。
func processCourseMutation(ctx context.Context, scoped *store, owner string, mut syncMutation, digest string) (syncMutationResult, error) {
	res := syncResultBase(mut)
	var course Course
	hasBody := hasSyncBody(mut)
	if hasBody {
		if err := json.Unmarshal(mut.Body, &course); err != nil {
			res.Status = "invalid"
			res.Message = "教材无效"
			return res, nil
		}
		if course.ID != "" && course.ID != mut.ID {
			res.Status = "invalid"
			res.Message = "教材 ID 与 mutation 不一致"
			return res, nil
		}
		course.ID = mut.ID
		if mut.Op == "delete" {
			course.Deleted = true
		}
		if err := validateCourse(&course); err != nil {
			res.Status = "invalid"
			res.Message = err.Error()
			return res, nil
		}
	} else if mut.Op != "delete" {
		res.Status = "invalid"
		res.Message = "教材缺少内容"
		return res, nil
	}

	tx, err := scoped.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if conflictRes, isConflict, cErr := casConflictResult(ctx, tx, res, owner, "courses", mut.ID, mut.BaseVersion); cErr != nil {
		return res, cErr
	} else if isConflict {
		return conflictRes, nil
	}
	var newVersion int64
	var newOp string
	if !hasBody {
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_records WHERE owner=? AND kind='courses' AND id=?", owner, mut.ID); err != nil {
			return res, err
		}
		v, err := recordSyncDeleteTx(ctx, tx, owner, "courses", mut.ID)
		if err != nil {
			return res, err
		}
		newVersion, newOp = v, "delete"
	} else {
		// 软删复活守卫与旧 POST /api/courses 一字对齐。
		if prevBody, exists, bErr := getRecordBodyTx(ctx, tx, owner, "courses", mut.ID); bErr == nil && exists {
			var prev Course
			if json.Unmarshal([]byte(prevBody), &prev) == nil && prev.Deleted && !course.Deleted && !course.Restore {
				res.Status = "conflict"
				res.Message = "教材已删除"
				if v, _, vExists, _ := getRecordVersionTx(ctx, tx, owner, "courses", mut.ID); vExists {
					res.ServerVersion = v
					res.Version = v
				}
				res.ServerRecord = json.RawMessage(prevBody)
				return res, nil
			}
		} else if bErr != nil {
			return res, bErr
		}
		course.Restore = false
		if course.Deleted {
			if _, _, err := scoped.deleteCourseTx(tx, course); err != nil {
				return res, err
			}
			course.Deleted = true
			course.Restore = false
			v, _, _, err := getRecordVersionTx(ctx, tx, owner, "courses", mut.ID)
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, "delete"
		} else {
			body, _ := json.Marshal(course)
			if _, err := tx.ExecContext(ctx, "INSERT INTO user_records(owner,kind,id,body) VALUES(?,'courses',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", owner, mut.ID, string(body)); err != nil {
				return res, err
			}
			v, op, err := recordSyncChangeTx(ctx, tx, owner, "courses", mut.ID, body, "")
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, op
		}
		res.Record, _ = json.Marshal(course)
	}
	res.Status = "ok"
	res.Op = newOp
	res.Version = newVersion
	res.ServerVersion = newVersion
	if err := insertSyncReceiptTx(ctx, tx, owner, mut.MutationID, digest, res); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// processCourseSectionMutation 处理 course_sections 的 upsert/delete（语义同上）。
// 带 body 的 delete 沿用 deleteCourseSectionTx（软删册次并解除卡片库挂接）；
// 非删除 upsert 校验所属教材存在且未删除（与旧 POST /api/course-sections 一致）；
// 无 body 的 delete 为硬删除行 + tombstone。
func processCourseSectionMutation(ctx context.Context, scoped *store, owner string, mut syncMutation, digest string) (syncMutationResult, error) {
	res := syncResultBase(mut)
	var section CourseSection
	hasBody := hasSyncBody(mut)
	if hasBody {
		if err := json.Unmarshal(mut.Body, &section); err != nil {
			res.Status = "invalid"
			res.Message = "册次无效"
			return res, nil
		}
		if section.ID != "" && section.ID != mut.ID {
			res.Status = "invalid"
			res.Message = "册次 ID 与 mutation 不一致"
			return res, nil
		}
		section.ID = mut.ID
		if mut.Op == "delete" {
			section.Deleted = true
		}
		if err := validateCourseSection(&section); err != nil {
			res.Status = "invalid"
			res.Message = err.Error()
			return res, nil
		}
	} else if mut.Op != "delete" {
		res.Status = "invalid"
		res.Message = "册次缺少内容"
		return res, nil
	}

	tx, err := scoped.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if conflictRes, isConflict, cErr := casConflictResult(ctx, tx, res, owner, "course_sections", mut.ID, mut.BaseVersion); cErr != nil {
		return res, cErr
	} else if isConflict {
		return conflictRes, nil
	}
	var newVersion int64
	var newOp string
	if !hasBody {
		if _, err := tx.ExecContext(ctx, "DELETE FROM user_records WHERE owner=? AND kind='course_sections' AND id=?", owner, mut.ID); err != nil {
			return res, err
		}
		v, err := recordSyncDeleteTx(ctx, tx, owner, "course_sections", mut.ID)
		if err != nil {
			return res, err
		}
		newVersion, newOp = v, "delete"
	} else {
		// 软删复活守卫与旧 POST /api/course-sections 一字对齐。
		if prevBody, exists, bErr := getRecordBodyTx(ctx, tx, owner, "course_sections", mut.ID); bErr == nil && exists {
			var prev CourseSection
			if json.Unmarshal([]byte(prevBody), &prev) == nil && prev.Deleted && !section.Deleted && !section.Restore {
				res.Status = "conflict"
				res.Message = "册次已删除"
				if v, _, vExists, _ := getRecordVersionTx(ctx, tx, owner, "course_sections", mut.ID); vExists {
					res.ServerVersion = v
					res.Version = v
				}
				res.ServerRecord = json.RawMessage(prevBody)
				return res, nil
			}
		} else if bErr != nil {
			return res, bErr
		}
		section.Restore = false
		if section.Deleted {
			if _, err := scoped.deleteCourseSectionTx(tx, section); err != nil {
				return res, err
			}
			section.Deleted = true
			section.Restore = false
			v, _, _, err := getRecordVersionTx(ctx, tx, owner, "course_sections", mut.ID)
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, "delete"
		} else {
			var course Course
			if err := readRecord(tx, owner, "courses", section.CourseID, &course); err != nil || course.Deleted {
				res.Status = "invalid"
				res.Message = "所属教材不存在或已删除"
				return res, nil
			}
			body, _ := json.Marshal(section)
			if _, err := tx.ExecContext(ctx, "INSERT INTO user_records(owner,kind,id,body) VALUES(?,'course_sections',?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", owner, mut.ID, string(body)); err != nil {
				return res, err
			}
			v, op, err := recordSyncChangeTx(ctx, tx, owner, "course_sections", mut.ID, body, "")
			if err != nil {
				return res, err
			}
			newVersion, newOp = v, op
		}
		res.Record, _ = json.Marshal(section)
	}
	res.Status = "ok"
	res.Op = newOp
	res.Version = newVersion
	res.ServerVersion = newVersion
	if err := insertSyncReceiptTx(ctx, tx, owner, mut.MutationID, digest, res); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// detachCardsFromCollectionTx 解绑卡片库下全部卡片（collectionId 置空），
// 每张被解绑卡片在同一事务内产生一条递增版本变更。
func detachCardsFromCollectionTx(ctx context.Context, tx *sql.Tx, owner, collectionID string) (int64, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,body FROM user_records WHERE owner=? AND kind='cards' AND json_extract(body,'$.collectionId')=?", owner, collectionID)
	if err != nil {
		return 0, err
	}
	type detached struct {
		id   string
		body string
	}
	var list []detached
	for rows.Next() {
		var d detached
		if scanErr := rows.Scan(&d.id, &d.body); scanErr != nil {
			rows.Close()
			return 0, scanErr
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(list) == 0 {
		return 0, nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE user_records SET body=json_set(body,'$.collectionId','') WHERE owner=? AND kind='cards' AND json_extract(body,'$.collectionId')=?", owner, collectionID); err != nil {
		return 0, err
	}
	for _, d := range list {
		var card Card
		if err := json.Unmarshal([]byte(d.body), &card); err != nil {
			continue
		}
		card.CollectionID = ""
		body, _ := json.Marshal(card)
		if _, _, err := recordSyncChangeTx(ctx, tx, owner, "cards", d.id, body, ""); err != nil {
			return 0, err
		}
	}
	return int64(len(list)), nil
}
