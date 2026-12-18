package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// R01 第二步：家庭完整备份 v2（ZIP）。
//
// 格式契约（manifest 与条目清单）：
//   manifest.json                format=wordy-family, version=2, exportedAt, timezone, entries[]
//   records/*.jsonl              每类实体一行一条 JSON（见 backupV2RecordPaths）
//   media/<sha256>.<wav|mp3>     仅自定义录音（source=upload），文件名即内容 SHA256
// manifest.entries 与 ZIP 内除 manifest 本身外的全部条目一一对应（path/bytes/count/sha256 必须全部吻合）。
//
// 安全不变量：导出不含 sessions/密码/管理员/审计/邮件配置；恢复时 owner/user_id/author_id 一律由当前
// 登录账号填充，不信任包内归属字段；全部 ID 重映射（不做文本替换）；冲突时 INSERT 失败整批回滚，
// 禁止 INSERT OR IGNORE 静默跳过。回执复用 import_requests 表（request_id="backup-v2:"+zipDigest），
// 保证重复 apply 返回同一结果。预览令牌为进程内内存短 TTL 映射（单实例部署取舍：多实例部署时
// preview/apply 必须落到同一实例，令牌过期/实例重启需重新预览）。

var (
	backupV2MaxCompressedBytes int64 = 64 << 20
	backupV2MaxEntries               = 5000
	backupV2MaxEntryBytes      int64 = 64 << 20
	backupV2MaxTotalBytes      int64 = 256 << 20
	backupV2TokenTTL                 = 10 * time.Minute
)

var backupV2RecordPaths = []string{
	"records/courses.jsonl",
	"records/course_sections.jsonl",
	"records/collections.jsonl",
	"records/cards.jsonl",
	"records/attempts.jsonl",
	"records/learners.jsonl",
	"records/practice_papers.jsonl",
	"records/practice_runs.jsonl",
	"records/practice_responses.jsonl",
	"records/assignments.jsonl",
	"records/assignment_targets.jsonl",
	"records/daily_review_plans.jsonl",
	"records/media_overrides.jsonl",
}

var backupV2RecordPathSet = func() map[string]bool {
	m := make(map[string]bool, len(backupV2RecordPaths))
	for _, p := range backupV2RecordPaths {
		m[p] = true
	}
	return m
}()

var backupV2MediaPathPattern = regexp.MustCompile(`^media/[0-9a-f]{64}\.(wav|mp3)$`)

type familyBackupManifest struct {
	Format     string        `json:"format"`
	Version    int           `json:"version"`
	ExportedAt string        `json:"exportedAt"`
	Timezone   string        `json:"timezone"`
	Entries    []backupEntry `json:"entries"`
}

type backupEntry struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Count  int64  `json:"count"`
	SHA256 string `json:"sha256"`
}

// restoreIDMap 是 kind -> old -> new 的全量 ID 重映射表。
type restoreIDMap map[string]map[string]string

func (m restoreIDMap) resolve(kind, old string, optional bool) (string, error) {
	if old == "" && optional {
		return "", nil
	}
	if v := m[kind][old]; v != "" {
		return v, nil
	}
	return "", fmt.Errorf("missing %s reference %q", kind, old)
}

type backupLearnerRecord struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	AvatarOrColor string `json:"avatarOrColor"`
	RoleType      string `json:"roleType"`
	Archived      bool   `json:"archived"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

type backupPaperRecord struct {
	ID   string        `json:"id"`
	Body practicePaper `json:"body"`
}

type backupRunRecord struct {
	ID        string `json:"id"`
	PaperID   string `json:"paperId"`
	LearnerID string `json:"learnerId"`
	Positions []int  `json:"positions"`
	RetryOf   string `json:"retryOf,omitempty"`
	UpdatedAt string `json:"updatedAt"`
}

type backupResponseRecord struct {
	RunID    string           `json:"runId"`
	Position int              `json:"position"`
	Body     practiceResponse `json:"body"`
}

type backupAssignmentRecord struct {
	ID              string   `json:"id"`
	PaperID         string   `json:"paperId"`
	Title           string   `json:"title"`
	CourseID        string   `json:"courseId,omitempty"`
	CourseSectionID string   `json:"courseSectionId,omitempty"`
	CollectionIDs   []string `json:"collectionIds"`
	CollectionNames []string `json:"collectionNames"`
	DueAt           string   `json:"dueAt,omitempty"`
	ExamMode        bool     `json:"examMode"`
	Withdrawn       bool     `json:"withdrawn"`
	WithdrawnAt     string   `json:"withdrawnAt,omitempty"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

type backupTargetRecord struct {
	ID           string `json:"id"`
	AssignmentID string `json:"assignmentId"`
	LearnerID    string `json:"learnerId"`
	RunID        string `json:"runId,omitempty"`
	StartedAt    string `json:"startedAt,omitempty"`
	CompletedAt  string `json:"completedAt,omitempty"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
}

type backupDailyPlanRecord struct {
	ID               string           `json:"id"`
	LearnerID        string           `json:"learnerId"`
	PlanDate         string           `json:"planDate"`
	SchedulerVersion string           `json:"schedulerVersion"`
	Items            []reviewPlanItem `json:"items"`
	CreatedAt        string           `json:"createdAt"`
}

type backupMediaRecord struct {
	Text   string `json:"text"`
	Speed  string `json:"speed"`
	Format string `json:"format"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Voice  string `json:"voice,omitempty"`
	Source string `json:"source"`
}

type backupRestoreToken struct {
	Owner     string
	Digest    string
	ExpiresAt time.Time
}

type familyBackupService struct {
	store *store
	media *mediaService
	now   func() time.Time

	mu            sync.Mutex
	tokens        map[string]backupRestoreToken
	exportGlobal  chan struct{}
	exportByOwner map[string]chan struct{}
}

func newFamilyBackupService(root *store, media *mediaService) *familyBackupService {
	svc := &familyBackupService{
		store:         root.rootStore(),
		media:         media,
		now:           time.Now,
		tokens:        map[string]backupRestoreToken{},
		exportGlobal:  make(chan struct{}, 2),
		exportByOwner: map[string]chan struct{}{},
	}
	root.rootStore().backup = svc
	return svc
}

func (svc *familyBackupService) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/backup/v2", svc.exportFamilyBackup)
	mux.HandleFunc("POST /api/restore/v2/preview", svc.previewFamilyRestore)
	mux.HandleFunc("POST /api/restore/v2/apply", svc.applyFamilyRestore)
}

// acquireExport 取得导出许可：每家庭 1、全局 2（进程内）。获取不到返回 ok=false（调用方回 429）。
func (svc *familyBackupService) acquireExport(owner string) (func(), bool) {
	svc.mu.Lock()
	ownerCh, ok := svc.exportByOwner[owner]
	if !ok {
		ownerCh = make(chan struct{}, 1)
		svc.exportByOwner[owner] = ownerCh
	}
	svc.mu.Unlock()
	select {
	case ownerCh <- struct{}{}:
	default:
		return nil, false
	}
	select {
	case svc.exportGlobal <- struct{}{}:
	default:
		<-ownerCh
		return nil, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-svc.exportGlobal
			<-ownerCh
		})
	}, true
}

func (svc *familyBackupService) backupV2Owner(w http.ResponseWriter, r *http.Request) (string, bool) {
	u := currentUser(r)
	if u == nil || u.ID == "" {
		http.Error(w, "请先登录", http.StatusUnauthorized)
		return "", false
	}
	if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
		http.Error(w, "当前为学习模式，仅家长模式可导出或恢复家庭备份", http.StatusForbidden)
		return "", false
	}
	return u.ID, true
}

// ---------------- 导出 ----------------

func (svc *familyBackupService) exportFamilyBackup(w http.ResponseWriter, r *http.Request) {
	owner, ok := svc.backupV2Owner(w, r)
	if !ok {
		return
	}
	release, acquired := svc.acquireExport(owner)
	if !acquired {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "家庭备份导出正在进行，请稍后再试", http.StatusTooManyRequests)
		return
	}
	defer release()

	tmp, err := os.CreateTemp("", "wordy-family-backup-*.zip")
	if err != nil {
		http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0600); err != nil {
		http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
		return
	}
	if err := svc.writeFamilyBackupZip(r.Context(), owner, tmp); err != nil {
		http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
		return
	}
	if actor, hasActor := auditActorFromRequest(r); hasActor {
		if err := svc.auditBackupExport(r, actor, owner); err != nil {
			http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
			return
		}
	}
	info, err := tmp.Stat()
	if err != nil {
		http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "家庭备份导出失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="wordy-family-backup.zip"`)
	http.ServeContent(w, r, "wordy-family-backup.zip", info.ModTime(), tmp)
}

func (svc *familyBackupService) auditBackupExport(r *http.Request, actor auditActor, owner string) error {
	svc.store.writerMutex().Lock()
	defer svc.store.writerMutex().Unlock()
	tx, err := svc.store.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertAuditLogTx(tx, auditEntry{
		Actor:         actor,
		Area:          auditAreaForOwner(owner, actor),
		Module:        "backups",
		Action:        "backup_export_v2",
		TargetType:    "backup",
		TargetID:      owner,
		TargetLabel:   "家庭备份 v2 导出",
		Summary:       "导出家庭备份 v2（ZIP）",
		ChangedFields: []string{"backup"},
		Details:       map[string]any{"format": "wordy-family", "version": 2},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

type backupCountWriter struct {
	w io.Writer
	n int64
}

func (w *backupCountWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.n += int64(n)
	return n, err
}

func writeBackupRows(ctx context.Context, z *zip.Writer, name string,
	rows *sql.Rows, decode func(*sql.Rows) (any, error)) (backupEntry, error) {
	defer rows.Close()
	entry := backupEntry{Path: name}
	w, err := z.Create(name)
	if err != nil {
		return entry, err
	}
	h := sha256.New()
	cw := &backupCountWriter{w: io.MultiWriter(w, h)}
	enc := json.NewEncoder(cw)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return entry, err
		}
		value, err := decode(rows)
		if err != nil {
			return entry, err
		}
		if err := enc.Encode(value); err != nil {
			return entry, err
		}
		entry.Count++
	}
	if err := rows.Err(); err != nil {
		return entry, err
	}
	entry.Bytes = cw.n
	entry.SHA256 = hex.EncodeToString(h.Sum(nil))
	return entry, nil
}

func mustJSONBodyRows(rows *sql.Rows, dest any) error {
	var body string
	if err := rows.Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), dest)
}

func (svc *familyBackupService) writeFamilyBackupZip(ctx context.Context, owner string, file *os.File) error {
	// 导出读事务全程纯读，迁移读池：此前占用写池单连接整程导出会阻塞写入。
	tx, err := svc.store.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var timezone string
	err = tx.QueryRowContext(ctx, "SELECT timezone FROM users WHERE id=?", owner).Scan(&timezone)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if timezone == "" {
		timezone = "Asia/Shanghai"
	}

	// 先加载学习档案（确定历史空归属作答的默认档案口径，与 GET /api/attempts 一致）。
	var learners []backupLearnerRecord
	{
		rows, err := tx.QueryContext(ctx, `SELECT id,name,avatar_or_color,role_type,archived,created_at,updated_at
			FROM learners WHERE user_id=? ORDER BY created_at ASC,id ASC`, owner)
		if err != nil {
			return err
		}
		for rows.Next() {
			var rec backupLearnerRecord
			var archived int
			if err := rows.Scan(&rec.ID, &rec.Name, &rec.AvatarOrColor, &rec.RoleType, &archived, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
				rows.Close()
				return err
			}
			rec.Archived = archived != 0
			learners = append(learners, rec)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	defaultLearnerID := ""
	if len(learners) > 0 {
		defaultLearnerID = learners[0].ID
	}

	zw := zip.NewWriter(file)
	entries := make([]backupEntry, 0, len(backupV2RecordPaths)+2)
	addEntry := func(e backupEntry, err error) error {
		if err != nil {
			return err
		}
		entries = append(entries, e)
		return nil
	}
	writeQuery := func(name, query string, args []any, decode func(*sql.Rows) (any, error)) error {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		e, err := writeBackupRows(ctx, zw, name, rows, decode)
		return addEntry(e, err)
	}

	if err := writeQuery("records/courses.jsonl",
		"SELECT body FROM user_records WHERE owner=? AND kind='courses' ORDER BY id", []any{owner},
		func(rows *sql.Rows) (any, error) {
			var v Course
			if err := mustJSONBodyRows(rows, &v); err != nil {
				return nil, err
			}
			v.Restore = false
			return v, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/course_sections.jsonl",
		"SELECT body FROM user_records WHERE owner=? AND kind='course_sections' ORDER BY id", []any{owner},
		func(rows *sql.Rows) (any, error) {
			var v CourseSection
			if err := mustJSONBodyRows(rows, &v); err != nil {
				return nil, err
			}
			v.Restore = false
			return v, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/collections.jsonl",
		"SELECT body FROM user_records WHERE owner=? AND kind='collections' ORDER BY id", []any{owner},
		func(rows *sql.Rows) (any, error) {
			var v Collection
			if err := mustJSONBodyRows(rows, &v); err != nil {
				return nil, err
			}
			v.Restore = false
			return v, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/cards.jsonl",
		"SELECT body FROM user_records WHERE owner=? AND kind='cards' ORDER BY id", []any{owner},
		func(rows *sql.Rows) (any, error) {
			var v Card
			if err := mustJSONBodyRows(rows, &v); err != nil {
				return nil, err
			}
			v.Restore = false
			return v, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/attempts.jsonl",
		"SELECT body FROM user_records WHERE owner=? AND kind='attempts' ORDER BY id", []any{owner},
		func(rows *sql.Rows) (any, error) {
			var v Attempt
			if err := mustJSONBodyRows(rows, &v); err != nil {
				return nil, err
			}
			if v.LearnerID == "" {
				if defaultLearnerID == "" {
					return nil, errors.New("attempt without learner in family without learners")
				}
				v.LearnerID = defaultLearnerID
			}
			return v, nil
		}); err != nil {
		return err
	}
	// learners.jsonl：逐行编码已加载的本家庭档案（不带 userId，恢复时由当前账号填充）。
	{
		name := "records/learners.jsonl"
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		h := sha256.New()
		cw := &backupCountWriter{w: io.MultiWriter(w, h)}
		enc := json.NewEncoder(cw)
		for _, rec := range learners {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := enc.Encode(rec); err != nil {
				return err
			}
		}
		entries = append(entries, backupEntry{Path: name, Bytes: cw.n, Count: int64(len(learners)), SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	if err := writeQuery("records/practice_papers.jsonl",
		`SELECT id,body FROM practice_papers WHERE author_id=? OR id IN (
			SELECT r.paper_id FROM practice_runs r JOIN learners l ON l.id=r.learner_id WHERE l.user_id=?) ORDER BY id`,
		[]any{owner, owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupPaperRecord
			var body string
			if err := rows.Scan(&rec.ID, &body); err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(body), &rec.Body); err != nil {
				return nil, err
			}
			return rec, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/practice_runs.jsonl",
		`SELECT r.id,r.paper_id,r.learner_id,r.positions,r.retry_of,r.updated_at
			FROM practice_runs r JOIN learners l ON l.id=r.learner_id WHERE l.user_id=? ORDER BY r.id`, []any{owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupRunRecord
			var positions []byte
			if err := rows.Scan(&rec.ID, &rec.PaperID, &rec.LearnerID, &positions, &rec.RetryOf, &rec.UpdatedAt); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(positions, &rec.Positions); err != nil {
				return nil, err
			}
			return rec, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/practice_responses.jsonl",
		`SELECT resp.run_id,resp.position,resp.body FROM practice_responses resp
			JOIN practice_runs r ON r.id=resp.run_id JOIN learners l ON l.id=r.learner_id
			WHERE l.user_id=? ORDER BY resp.run_id,resp.position`, []any{owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupResponseRecord
			var body string
			if err := rows.Scan(&rec.RunID, &rec.Position, &body); err != nil {
				return nil, err
			}
			if err := json.Unmarshal([]byte(body), &rec.Body); err != nil {
				return nil, err
			}
			return rec, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/assignments.jsonl",
		`SELECT id,paper_id,title,course_id,course_section_id,collection_ids,collection_names,due_at,exam_mode,withdrawn,withdrawn_at,created_at,updated_at
			FROM assignments WHERE owner_id=? ORDER BY id`, []any{owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupAssignmentRecord
			var examMode, withdrawn int
			var collIDs, collNames []byte
			if err := rows.Scan(&rec.ID, &rec.PaperID, &rec.Title, &rec.CourseID, &rec.CourseSectionID, &collIDs, &collNames,
				&rec.DueAt, &examMode, &withdrawn, &rec.WithdrawnAt, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(collIDs, &rec.CollectionIDs); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(collNames, &rec.CollectionNames); err != nil {
				return nil, err
			}
			if rec.CollectionIDs == nil {
				rec.CollectionIDs = []string{}
			}
			if rec.CollectionNames == nil {
				rec.CollectionNames = []string{}
			}
			rec.ExamMode = examMode != 0
			rec.Withdrawn = withdrawn != 0
			return rec, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/assignment_targets.jsonl",
		`SELECT id,assignment_id,learner_id,run_id,started_at,completed_at,created_at,updated_at
			FROM assignment_targets WHERE owner_id=? ORDER BY id`, []any{owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupTargetRecord
			if err := rows.Scan(&rec.ID, &rec.AssignmentID, &rec.LearnerID, &rec.RunID, &rec.StartedAt, &rec.CompletedAt, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
				return nil, err
			}
			return rec, nil
		}); err != nil {
		return err
	}
	if err := writeQuery("records/daily_review_plans.jsonl",
		`SELECT id,learner_id,plan_date,scheduler_version,items_json,created_at
			FROM daily_review_plans WHERE owner_id=? ORDER BY plan_date,id`, []any{owner},
		func(rows *sql.Rows) (any, error) {
			var rec backupDailyPlanRecord
			var items []byte
			if err := rows.Scan(&rec.ID, &rec.LearnerID, &rec.PlanDate, &rec.SchedulerVersion, &items, &rec.CreatedAt); err != nil {
				return nil, err
			}
			if err := json.Unmarshal(items, &rec.Items); err != nil {
				return nil, err
			}
			if rec.Items == nil {
				rec.Items = []reviewPlanItem{}
			}
			return rec, nil
		}); err != nil {
		return err
	}

	// media_overrides + 自定义录音文件：先收集元数据（关闭 rows 后再逐个取媒体行与文件）。
	type mediaExportItem struct {
		record backupMediaRecord
		media  Media
	}
	var mediaItems []mediaExportItem
	{
		rows, err := tx.QueryContext(ctx, "SELECT text,speed,media_id FROM media_overrides WHERE user_id=? ORDER BY text,speed", owner)
		if err != nil {
			return err
		}
		type overrideRow struct{ text, speed, mediaID string }
		var overrideRows []overrideRow
		for rows.Next() {
			var row overrideRow
			if err := rows.Scan(&row.text, &row.speed, &row.mediaID); err != nil {
				rows.Close()
				return err
			}
			overrideRows = append(overrideRows, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if len(overrideRows) > 0 && (svc.media == nil) {
			return errors.New("media service unavailable")
		}
		for _, row := range overrideRows {
			var body string
			if err := tx.QueryRowContext(ctx, "SELECT body FROM media WHERE id=?", row.mediaID).Scan(&body); err != nil {
				return fmt.Errorf("custom recording metadata missing: %w", err)
			}
			var media Media
			if err := json.Unmarshal([]byte(body), &media); err != nil {
				return err
			}
			if media.Source != "upload" {
				// 仅自定义录音可迁移；共享可再生语音不导出（见格式契约）。
				continue
			}
			rec := backupMediaRecord{
				Text: normalizedMediaText(row.text), Speed: row.speed,
				Format: media.fileFormat(), SHA256: media.SHA256, Bytes: int64(media.Bytes),
				Voice: media.Voice, Source: media.Source,
			}
			mediaItems = append(mediaItems, mediaExportItem{record: rec, media: media})
		}
	}
	{
		name := "records/media_overrides.jsonl"
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		h := sha256.New()
		cw := &backupCountWriter{w: io.MultiWriter(w, h)}
		enc := json.NewEncoder(cw)
		for _, item := range mediaItems {
			if err := enc.Encode(item.record); err != nil {
				return err
			}
		}
		entries = append(entries, backupEntry{Path: name, Bytes: cw.n, Count: int64(len(mediaItems)), SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	for _, item := range mediaItems {
		if err := ctx.Err(); err != nil {
			return err
		}
		filename := svc.media.filename(item.media)
		f, err := os.Open(filename)
		if err != nil {
			return fmt.Errorf("custom recording file missing: %w", err)
		}
		entryName := "media/" + item.record.SHA256 + "." + item.record.Format
		w, err := zw.Create(entryName)
		if err != nil {
			f.Close()
			return err
		}
		h := sha256.New()
		cw := &backupCountWriter{w: io.MultiWriter(w, h)}
		n, copyErr := io.Copy(cw, f)
		f.Close()
		if copyErr != nil {
			return copyErr
		}
		if hex.EncodeToString(h.Sum(nil)) != item.record.SHA256 {
			return errors.New("custom recording content hash mismatch on disk")
		}
		entries = append(entries, backupEntry{Path: entryName, Bytes: n, Count: 1, SHA256: item.record.SHA256})
	}

	manifest := familyBackupManifest{
		Format:     "wordy-family",
		Version:    2,
		ExportedAt: svc.now().UTC().Format(time.RFC3339Nano),
		Timezone:   timezone,
		Entries:    entries,
	}
	manifestBody, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	mw, err := zw.Create("manifest.json")
	if err != nil {
		return err
	}
	if _, err := mw.Write(manifestBody); err != nil {
		return err
	}
	return zw.Close()
}

// ---------------- 解析与校验（preview/apply 共用） ----------------

type backupIssue struct {
	status int
	text   string
}

func (e backupIssue) Error() string { return e.text }

type backupPackage struct {
	Manifest       familyBackupManifest
	Digest         string
	Courses        []Course
	Sections       []CourseSection
	Collections    []Collection
	Cards          []Card
	Attempts       []Attempt
	Learners       []backupLearnerRecord
	Papers         []backupPaperRecord
	Runs           []backupRunRecord
	Responses      []backupResponseRecord
	Assignments    []backupAssignmentRecord
	Targets        []backupTargetRecord
	DailyPlans     []backupDailyPlanRecord
	MediaOverrides []backupMediaRecord
	MediaFiles     map[string][]byte // sha256 -> content
	MediaPaths     map[string]string // sha256 -> zip path
}

func backupV2Counts(pkg *backupPackage) map[string]int64 {
	return map[string]int64{
		"courses":        int64(len(pkg.Courses)),
		"courseSections": int64(len(pkg.Sections)),
		"collections":    int64(len(pkg.Collections)),
		"cards":          int64(len(pkg.Cards)),
		"attempts":       int64(len(pkg.Attempts)),
		"learners":       int64(len(pkg.Learners)),
		"papers":         int64(len(pkg.Papers)),
		"runs":           int64(len(pkg.Runs)),
		"responses":      int64(len(pkg.Responses)),
		"assignments":    int64(len(pkg.Assignments)),
		"targets":        int64(len(pkg.Targets)),
		"dailyPlans":     int64(len(pkg.DailyPlans)),
		"mediaOverrides": int64(len(pkg.MediaOverrides)),
		"mediaFiles":     int64(len(pkg.MediaFiles)),
	}
}

func readBackupV2Body(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, backupV2MaxCompressedBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "备份文件超过大小限制", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "备份文件无效", http.StatusBadRequest)
		}
		return nil, false
	}
	if len(data) == 0 {
		http.Error(w, "备份文件无效", http.StatusBadRequest)
		return nil, false
	}
	return data, true
}

func decodeBackupJSONL[T any](data []byte) ([]T, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var out []T
	for {
		var v T
		err := dec.Decode(&v)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

func decodeBackupJSONStrict(data []byte, dest any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("trailing data after JSON value")
	}
	return nil
}

func parseFamilyBackupZip(data []byte) (*backupPackage, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, backupIssue{http.StatusBadRequest, "备份文件不是有效的 ZIP"}
	}
	if len(zr.File) > backupV2MaxEntries {
		return nil, backupIssue{http.StatusRequestEntityTooLarge, "备份条目数超过限制"}
	}
	contents := map[string][]byte{}
	hashes := map[string]string{}
	var totalDeclared int64
	for _, f := range zr.File {
		name := f.Name
		if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
			return nil, backupIssue{http.StatusBadRequest, "备份含非法路径条目；未恢复任何数据"}
		}
		if path.Clean(name) != name {
			return nil, backupIssue{http.StatusBadRequest, "备份含非法路径条目；未恢复任何数据"}
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." || seg == "." || seg == "" {
				return nil, backupIssue{http.StatusBadRequest, "备份含非法路径条目；未恢复任何数据"}
			}
		}
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			return nil, backupIssue{http.StatusBadRequest, "备份含不允许的条目类型；未恢复任何数据"}
		}
		isMedia := backupV2MediaPathPattern.MatchString(name)
		if name != "manifest.json" && !backupV2RecordPathSet[name] && !isMedia {
			return nil, backupIssue{http.StatusBadRequest, "备份含未知路径条目；未恢复任何数据"}
		}
		if _, dup := contents[name]; dup {
			return nil, backupIssue{http.StatusBadRequest, "备份含重复条目；未恢复任何数据"}
		}
		if f.UncompressedSize64 > uint64(backupV2MaxEntryBytes) {
			return nil, backupIssue{http.StatusRequestEntityTooLarge, "备份单个条目超过大小限制"}
		}
		totalDeclared += int64(f.UncompressedSize64)
		if totalDeclared > backupV2MaxTotalBytes {
			return nil, backupIssue{http.StatusRequestEntityTooLarge, "备份解压总大小超过限制"}
		}
		rc, err := f.Open()
		if err != nil {
			return nil, backupIssue{http.StatusBadRequest, "备份 ZIP 条目不可读"}
		}
		content, err := io.ReadAll(io.LimitReader(rc, backupV2MaxEntryBytes+1))
		rc.Close()
		if err != nil {
			return nil, backupIssue{http.StatusBadRequest, "备份 ZIP 条目不可读"}
		}
		if int64(len(content)) > backupV2MaxEntryBytes {
			return nil, backupIssue{http.StatusRequestEntityTooLarge, "备份单个条目超过大小限制"}
		}
		sum := sha256.Sum256(content)
		contents[name] = content
		hashes[name] = hex.EncodeToString(sum[:])
	}
	if int64(sumBytes(contents)) > backupV2MaxTotalBytes {
		return nil, backupIssue{http.StatusRequestEntityTooLarge, "备份解压总大小超过限制"}
	}
	manifestData, ok := contents["manifest.json"]
	if !ok {
		return nil, backupIssue{http.StatusBadRequest, "备份缺少 manifest.json；未恢复任何数据"}
	}
	for _, required := range backupV2RecordPaths {
		if _, ok := contents[required]; !ok {
			return nil, backupIssue{http.StatusBadRequest, "备份缺少必需条目 " + required + "；未恢复任何数据"}
		}
	}
	pkg := &backupPackage{MediaFiles: map[string][]byte{}, MediaPaths: map[string]string{}}
	if err := decodeBackupJSONStrict(manifestData, &pkg.Manifest); err != nil {
		return nil, backupIssue{http.StatusBadRequest, "备份 manifest 无效；未恢复任何数据"}
	}
	if pkg.Manifest.Format != "wordy-family" || pkg.Manifest.Version != 2 {
		return nil, backupIssue{http.StatusBadRequest, "不支持的备份格式或版本；未恢复任何数据"}
	}
	if pkg.Manifest.Timezone != "" {
		if _, err := time.LoadLocation(pkg.Manifest.Timezone); err != nil {
			return nil, backupIssue{http.StatusBadRequest, "备份时区无效；未恢复任何数据"}
		}
	}
	if pkg.Manifest.ExportedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, pkg.Manifest.ExportedAt); err != nil {
			return nil, backupIssue{http.StatusBadRequest, "备份导出时间无效；未恢复任何数据"}
		}
	}
	// manifest 条目必须与实际条目（除 manifest 本身）严格一一对应。
	manifestPaths := map[string]backupEntry{}
	for _, e := range pkg.Manifest.Entries {
		if e.Path == "manifest.json" {
			return nil, backupIssue{http.StatusBadRequest, "备份 manifest 条目清单无效；未恢复任何数据"}
		}
		if _, dup := manifestPaths[e.Path]; dup {
			return nil, backupIssue{http.StatusBadRequest, "备份 manifest 条目重复；未恢复任何数据"}
		}
		manifestPaths[e.Path] = e
	}
	for name, content := range contents {
		if name == "manifest.json" {
			continue
		}
		e, ok := manifestPaths[name]
		if !ok {
			return nil, backupIssue{http.StatusBadRequest, "备份条目未登记在 manifest 中；未恢复任何数据"}
		}
		if e.Bytes != int64(len(content)) || e.SHA256 != hashes[name] {
			return nil, backupIssue{http.StatusBadRequest, "备份条目哈希或字节数不符；未恢复任何数据"}
		}
		delete(manifestPaths, name)
	}
	if len(manifestPaths) > 0 {
		return nil, backupIssue{http.StatusBadRequest, "备份 manifest 含不存在的条目；未恢复任何数据"}
	}

	parse := func(name string, dest func([]byte) error) error {
		if err := dest(contents[name]); err != nil {
			return backupIssue{http.StatusBadRequest, "备份记录无效（" + name + "）；未恢复任何数据"}
		}
		return nil
	}
	if err := parse("records/courses.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[Course](b); pkg.Courses = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/course_sections.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[CourseSection](b); pkg.Sections = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/collections.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[Collection](b); pkg.Collections = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/cards.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[Card](b); pkg.Cards = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/attempts.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[Attempt](b); pkg.Attempts = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/learners.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[backupLearnerRecord](b); pkg.Learners = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/practice_papers.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[backupPaperRecord](b); pkg.Papers = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/practice_runs.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[backupRunRecord](b); pkg.Runs = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/practice_responses.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[backupResponseRecord](b); pkg.Responses = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/assignments.jsonl", func(b []byte) error {
		v, e := decodeBackupJSONL[backupAssignmentRecord](b)
		pkg.Assignments = v
		return e
	}); err != nil {
		return nil, err
	}
	if err := parse("records/assignment_targets.jsonl", func(b []byte) error { v, e := decodeBackupJSONL[backupTargetRecord](b); pkg.Targets = v; return e }); err != nil {
		return nil, err
	}
	if err := parse("records/daily_review_plans.jsonl", func(b []byte) error {
		v, e := decodeBackupJSONL[backupDailyPlanRecord](b)
		pkg.DailyPlans = v
		return e
	}); err != nil {
		return nil, err
	}
	if err := parse("records/media_overrides.jsonl", func(b []byte) error {
		v, e := decodeBackupJSONL[backupMediaRecord](b)
		pkg.MediaOverrides = v
		return e
	}); err != nil {
		return nil, err
	}
	for name, content := range contents {
		if backupV2MediaPathPattern.MatchString(name) {
			sha := strings.TrimSuffix(strings.TrimPrefix(name, "media/"), filepath.Ext(name))
			pkg.MediaFiles[sha] = content
			pkg.MediaPaths[sha] = name
		}
	}
	// 逐条目计数必须与 manifest 一致。
	expectedCounts := map[string]int64{
		"records/courses.jsonl":            int64(len(pkg.Courses)),
		"records/course_sections.jsonl":    int64(len(pkg.Sections)),
		"records/collections.jsonl":        int64(len(pkg.Collections)),
		"records/cards.jsonl":              int64(len(pkg.Cards)),
		"records/attempts.jsonl":           int64(len(pkg.Attempts)),
		"records/learners.jsonl":           int64(len(pkg.Learners)),
		"records/practice_papers.jsonl":    int64(len(pkg.Papers)),
		"records/practice_runs.jsonl":      int64(len(pkg.Runs)),
		"records/practice_responses.jsonl": int64(len(pkg.Responses)),
		"records/assignments.jsonl":        int64(len(pkg.Assignments)),
		"records/assignment_targets.jsonl": int64(len(pkg.Targets)),
		"records/daily_review_plans.jsonl": int64(len(pkg.DailyPlans)),
		"records/media_overrides.jsonl":    int64(len(pkg.MediaOverrides)),
	}
	for _, e := range pkg.Manifest.Entries {
		want, isRecord := expectedCounts[e.Path]
		if isRecord {
			if e.Count != want {
				return nil, backupIssue{http.StatusBadRequest, "备份条目计数不符；未恢复任何数据"}
			}
		} else if e.Count != 1 {
			return nil, backupIssue{http.StatusBadRequest, "备份媒体条目计数无效；未恢复任何数据"}
		}
	}
	for name, content := range pkg.MediaFiles {
		ext := filepath.Ext(pkg.MediaPaths[name])
		format := strings.TrimPrefix(ext, ".")
		if !validRecording(format, content) {
			return nil, backupIssue{http.StatusBadRequest, "备份媒体文件格式或签名无效；未恢复任何数据"}
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != name {
			return nil, backupIssue{http.StatusBadRequest, "备份媒体文件内容哈希与文件名不符；未恢复任何数据"}
		}
	}
	if err := validateBackupPackage(pkg); err != nil {
		return nil, err
	}
	return pkg, nil
}

func sumBytes(m map[string][]byte) int {
	total := 0
	for _, v := range m {
		total += len(v)
	}
	return total
}

func validateBackupPackage(pkg *backupPackage) error {
	bad := func(text string) error { return backupIssue{http.StatusBadRequest, text} }
	learnerIDs := map[string]bool{}
	for i := range pkg.Learners {
		rec := &pkg.Learners[i]
		name, avatar, roleType, err := validateLearnerInput(rec.Name, rec.AvatarOrColor, rec.RoleType)
		if err != nil {
			return bad("备份学习档案无效；未恢复任何数据")
		}
		rec.Name, rec.AvatarOrColor, rec.RoleType = name, avatar, roleType
		if _, err := time.Parse(time.RFC3339Nano, rec.CreatedAt); err != nil {
			return bad("备份学习档案时间无效；未恢复任何数据")
		}
		if _, err := time.Parse(time.RFC3339Nano, rec.UpdatedAt); err != nil {
			return bad("备份学习档案时间无效；未恢复任何数据")
		}
		learnerIDs[rec.ID] = true
	}
	if len(learnerIDs) != len(pkg.Learners) {
		return bad("备份含重复的学习档案 ID；未恢复任何数据")
	}
	for i := range pkg.Learners {
		if pkg.Learners[i].ID == "" || len(pkg.Learners[i].ID) > 100 {
			return bad("备份含无效的学习档案 ID；未恢复任何数据")
		}
	}
	courseIDs := map[string]bool{}
	for i := range pkg.Courses {
		if err := validateCourse(&pkg.Courses[i]); err != nil {
			return bad("备份教材无效；未恢复任何数据")
		}
		pkg.Courses[i].Restore = false
		courseIDs[pkg.Courses[i].ID] = true
	}
	if len(courseIDs) != len(pkg.Courses) {
		return bad("备份含重复的教材 ID；未恢复任何数据")
	}
	sectionIDs := map[string]bool{}
	for i := range pkg.Sections {
		if err := validateCourseSection(&pkg.Sections[i]); err != nil {
			return bad("备份册次无效；未恢复任何数据")
		}
		pkg.Sections[i].Restore = false
		if !courseIDs[pkg.Sections[i].CourseID] {
			return bad("备份册次引用了缺失的教材；未恢复任何数据")
		}
		sectionIDs[pkg.Sections[i].ID] = true
	}
	if len(sectionIDs) != len(pkg.Sections) {
		return bad("备份含重复的册次 ID；未恢复任何数据")
	}
	collectionIDs := map[string]bool{}
	for i := range pkg.Collections {
		if err := validateCollection(&pkg.Collections[i]); err != nil {
			return bad("备份卡片库无效；未恢复任何数据")
		}
		cleanEmptyCollectionLabels(&pkg.Collections[i])
		pkg.Collections[i].Restore = false
		if pkg.Collections[i].CourseSectionID != "" && !sectionIDs[pkg.Collections[i].CourseSectionID] {
			return bad("备份卡片库引用了缺失的册次；未恢复任何数据")
		}
		collectionIDs[pkg.Collections[i].ID] = true
	}
	if len(collectionIDs) != len(pkg.Collections) {
		return bad("备份含重复的卡片库 ID；未恢复任何数据")
	}
	cardIDs := map[string]bool{}
	cardsByID := map[string]Card{}
	for i := range pkg.Cards {
		if err := validateCard(&pkg.Cards[i]); err != nil {
			return bad("备份卡片无效；未恢复任何数据")
		}
		pkg.Cards[i].Restore = false
		if pkg.Cards[i].CollectionID != "" && !collectionIDs[pkg.Cards[i].CollectionID] {
			return bad("备份卡片引用了缺失的卡片库；未恢复任何数据")
		}
		cardIDs[pkg.Cards[i].ID] = true
		cardsByID[pkg.Cards[i].ID] = pkg.Cards[i]
	}
	if len(cardIDs) != len(pkg.Cards) {
		return bad("备份含重复的卡片 ID；未恢复任何数据")
	}
	attemptIDs := map[string]bool{}
	for i := range pkg.Attempts {
		att := pkg.Attempts[i]
		if err := validateAttempt(att); err != nil {
			return bad("备份答题记录无效；未恢复任何数据")
		}
		if att.LearnerID == "" || !learnerIDs[att.LearnerID] {
			return bad("备份答题记录归属未映射；未恢复任何数据")
		}
		card, ok := cardsByID[att.CardID]
		if !ok {
			return bad("备份答题记录引用了缺失的卡片；未恢复任何数据")
		}
		checkAtt := att
		if err := restoreAttemptResult(card, &checkAtt); err != nil {
			return bad("备份答题结果或版本无效；未恢复任何数据")
		}
		attemptIDs[att.ID] = true
	}
	if len(attemptIDs) != len(pkg.Attempts) {
		return bad("备份含重复的答题记录 ID；未恢复任何数据")
	}
	paperIDs := map[string]bool{}
	papersByID := map[string]backupPaperRecord{}
	for i := range pkg.Papers {
		rec := &pkg.Papers[i]
		if rec.ID == "" || len(rec.ID) > 100 {
			return bad("备份试卷 ID 无效；未恢复任何数据")
		}
		if utf8.RuneCountInString(rec.Body.Config.Title) == 0 || utf8.RuneCountInString(rec.Body.Config.Title) > 80 {
			return bad("备份试卷标题无效；未恢复任何数据")
		}
		if len(rec.Body.Questions) == 0 || len(rec.Body.Questions) > practiceQuestionLimit {
			return bad("备份试卷题目无效；未恢复任何数据")
		}
		if rec.Body.Config.CollectionID != "" && !collectionIDs[rec.Body.Config.CollectionID] {
			return bad("备份试卷引用了缺失的卡片库；未恢复任何数据")
		}
		for _, id := range rec.Body.Config.CollectionIDs {
			if !collectionIDs[id] {
				return bad("备份试卷引用了缺失的卡片库；未恢复任何数据")
			}
		}
		for _, id := range rec.Body.Config.CardIDs {
			if !cardIDs[id] {
				return bad("备份试卷引用了缺失的卡片；未恢复任何数据")
			}
		}
		modes := map[string]bool{}
		for _, m := range practiceModes {
			modes[m] = true
		}
		for _, q := range rec.Body.Questions {
			if !modes[q.Mode] {
				return bad("备份试卷含未知题型；未恢复任何数据")
			}
			if !cardIDs[q.Card.ID] {
				return bad("备份试卷冻结题面引用了缺失的卡片；未恢复任何数据")
			}
		}
		if paperIDs[rec.ID] {
			return bad("备份含重复的试卷 ID；未恢复任何数据")
		}
		paperIDs[rec.ID] = true
		papersByID[rec.ID] = *rec
	}
	_ = papersByID
	runIDs := map[string]bool{}
	runsByID := map[string]backupRunRecord{}
	for i := range pkg.Runs {
		rec := pkg.Runs[i]
		if rec.ID == "" || len(rec.ID) > 100 || runIDs[rec.ID] {
			return bad("备份练习记录 ID 无效或重复；未恢复任何数据")
		}
		paper, ok := papersByID[rec.PaperID]
		if !ok {
			return bad("备份练习记录引用了缺失的试卷；未恢复任何数据")
		}
		if !learnerIDs[rec.LearnerID] {
			return bad("备份练习记录归属未映射；未恢复任何数据")
		}
		if len(rec.Positions) == 0 {
			return bad("备份练习题序无效；未恢复任何数据")
		}
		for _, pos := range rec.Positions {
			if pos < 0 || pos >= len(paper.Body.Questions) {
				return bad("备份练习题序越界；未恢复任何数据")
			}
		}
		if rec.RetryOf == rec.ID {
			return bad("备份练习重试引用无效；未恢复任何数据")
		}
		if _, err := time.Parse(time.RFC3339Nano, rec.UpdatedAt); err != nil {
			// 旧时间格式（practiceTimestamp）也是合法历史值，不要误拒。
			if _, err2 := time.Parse("2006-01-02T15:04:05.000000000Z", rec.UpdatedAt); err2 != nil {
				return bad("备份练习更新时间无效；未恢复任何数据")
			}
		}
		runIDs[rec.ID] = true
		runsByID[rec.ID] = rec
	}
	for _, rec := range pkg.Runs {
		if rec.RetryOf != "" && !runIDs[rec.RetryOf] {
			return bad("备份练习重试引用了缺失的记录；未恢复任何数据")
		}
	}
	seenResponses := map[string]bool{}
	for _, rec := range pkg.Responses {
		run, ok := runsByID[rec.RunID]
		if !ok {
			return bad("备份响应引用了缺失的练习记录；未恢复任何数据")
		}
		if rec.Position < 0 || rec.Position >= len(run.Positions) {
			return bad("备份响应位置越界；未恢复任何数据")
		}
		key := fmt.Sprintf("%s/%d", rec.RunID, rec.Position)
		if seenResponses[key] {
			return bad("备份含重复的练习响应；未恢复任何数据")
		}
		seenResponses[key] = true
		if rec.Body.AttemptID != "" && !attemptIDs[rec.Body.AttemptID] {
			return bad("备份响应引用了缺失的答题记录；未恢复任何数据")
		}
	}
	assignmentIDs := map[string]bool{}
	for _, rec := range pkg.Assignments {
		if rec.ID == "" || len(rec.ID) > 100 || assignmentIDs[rec.ID] {
			return bad("备份任务 ID 无效或重复；未恢复任何数据")
		}
		if !paperIDs[rec.PaperID] {
			return bad("备份任务引用了缺失的试卷；未恢复任何数据")
		}
		if rec.CourseID != "" && !courseIDs[rec.CourseID] {
			return bad("备份任务引用了缺失的教材；未恢复任何数据")
		}
		if rec.CourseSectionID != "" && !sectionIDs[rec.CourseSectionID] {
			return bad("备份任务引用了缺失的册次；未恢复任何数据")
		}
		for _, id := range rec.CollectionIDs {
			if !collectionIDs[id] {
				return bad("备份任务引用了缺失的卡片库；未恢复任何数据")
			}
		}
		if utf8.RuneCountInString(rec.Title) == 0 || utf8.RuneCountInString(rec.Title) > 80 {
			return bad("备份任务标题无效；未恢复任何数据")
		}
		assignmentIDs[rec.ID] = true
	}
	targetIDs := map[string]bool{}
	seenTargets := map[string]bool{}
	for _, rec := range pkg.Targets {
		if rec.ID == "" || len(rec.ID) > 100 || targetIDs[rec.ID] {
			return bad("备份任务目标 ID 无效或重复；未恢复任何数据")
		}
		if !assignmentIDs[rec.AssignmentID] || !learnerIDs[rec.LearnerID] {
			return bad("备份任务目标引用缺失；未恢复任何数据")
		}
		if rec.RunID != "" && !runIDs[rec.RunID] {
			return bad("备份任务目标引用了缺失的练习记录；未恢复任何数据")
		}
		key := rec.AssignmentID + "/" + rec.LearnerID
		if seenTargets[key] {
			return bad("备份含重复的任务目标；未恢复任何数据")
		}
		seenTargets[key] = true
		targetIDs[rec.ID] = true
	}
	planIDs := map[string]bool{}
	seenPlans := map[string]bool{}
	for _, rec := range pkg.DailyPlans {
		if rec.ID == "" || len(rec.ID) > 100 || planIDs[rec.ID] {
			return bad("备份复习计划 ID 无效或重复；未恢复任何数据")
		}
		if !learnerIDs[rec.LearnerID] {
			return bad("备份复习计划归属未映射；未恢复任何数据")
		}
		if _, err := time.Parse("2006-01-02", rec.PlanDate); err != nil {
			return bad("备份复习计划日期无效；未恢复任何数据")
		}
		key := rec.LearnerID + "/" + rec.PlanDate
		if seenPlans[key] {
			return bad("备份含重复的复习计划；未恢复任何数据")
		}
		seenPlans[key] = true
		if rec.SchedulerVersion == "" {
			return bad("备份复习计划版本无效；未恢复任何数据")
		}
		for _, item := range rec.Items {
			if !cardIDs[item.CardID] {
				return bad("备份复习计划引用了缺失的卡片；未恢复任何数据")
			}
			if item.CollectionID != "" && !collectionIDs[item.CollectionID] {
				return bad("备份复习计划引用了缺失的卡片库；未恢复任何数据")
			}
		}
		planIDs[rec.ID] = true
	}
	seenMedia := map[string]bool{}
	for _, rec := range pkg.MediaOverrides {
		if !validMediaRequest(rec.Text, rec.Speed) {
			return bad("备份自定义录音条目无效；未恢复任何数据")
		}
		if rec.Format != "wav" && rec.Format != "mp3" {
			return bad("备份自定义录音格式无效；未恢复任何数据")
		}
		if rec.Source != "" && rec.Source != "upload" {
			return bad("备份自定义录音来源无效；未恢复任何数据")
		}
		if len(rec.SHA256) != 64 {
			return bad("备份自定义录音哈希无效；未恢复任何数据")
		}
		content, ok := pkg.MediaFiles[rec.SHA256]
		if !ok {
			return bad("备份自定义录音文件缺失；未恢复任何数据")
		}
		if rec.Bytes != int64(len(content)) || !validRecording(rec.Format, content) {
			return bad("备份自定义录音内容校验失败；未恢复任何数据")
		}
		ext := strings.TrimPrefix(filepath.Ext(pkg.MediaPaths[rec.SHA256]), ".")
		if ext != rec.Format {
			return bad("备份自定义录音格式与文件扩展名不符；未恢复任何数据")
		}
		key := normalizedMediaText(rec.Text) + "/" + rec.Speed
		if seenMedia[key] {
			return bad("备份含重复的自定义录音条目；未恢复任何数据")
		}
		seenMedia[key] = true
	}
	return nil
}

// ---------------- preview ----------------

type backupPreviewResponse struct {
	Token             string           `json:"token"`
	Digest            string           `json:"digest"`
	Format            string           `json:"format"`
	Version           int              `json:"version"`
	ExportedAt        string           `json:"exportedAt"`
	Timezone          string           `json:"timezone"`
	ExpiresAt         string           `json:"expiresAt"`
	Counts            map[string]int64 `json:"counts"`
	Conflicts         map[string]int64 `json:"conflicts"`
	BlockingConflicts int64            `json:"blockingConflicts"`
	NonMigratable     int64            `json:"nonMigratable"`
}

func (svc *familyBackupService) summarizePreview(owner string, pkg *backupPackage) (map[string]int64, int64, error) {
	conflicts := map[string]int64{}
	var blocking int64
	existsCount := func(query string, args ...any) (int64, error) {
		var n int64
		err := svc.store.QueryRow(query, args...).Scan(&n)
		return n, err
	}
	add := func(kind string, query string, ids []string, buildArgs func(string) []any) error {
		var total int64
		for _, id := range ids {
			n, err := existsCount(query, buildArgs(id)...)
			if err != nil {
				return err
			}
			total += n
		}
		conflicts[kind] = total
		return nil
	}
	if err := add("learners", "SELECT COUNT(*) FROM learners WHERE id=?",
		collect(len(pkg.Learners), func(i int) string { return pkg.Learners[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	recordKinds := []struct {
		kind string
		ids  []string
		db   string
	}{
		{"courses", collect(len(pkg.Courses), func(i int) string { return pkg.Courses[i].ID }), "courses"},
		{"courseSections", collect(len(pkg.Sections), func(i int) string { return pkg.Sections[i].ID }), "course_sections"},
		{"collections", collect(len(pkg.Collections), func(i int) string { return pkg.Collections[i].ID }), "collections"},
		{"cards", collect(len(pkg.Cards), func(i int) string { return pkg.Cards[i].ID }), "cards"},
		{"attempts", collect(len(pkg.Attempts), func(i int) string { return pkg.Attempts[i].ID }), "attempts"},
	}
	for _, rk := range recordKinds {
		kind := rk.kind
		if err := add(kind, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind=? AND id=?",
			rk.ids, func(id string) []any { return []any{owner, rk.db, id} }); err != nil {
			return nil, 0, err
		}
	}
	if err := add("papers", "SELECT COUNT(*) FROM practice_papers WHERE id=?",
		collect(len(pkg.Papers), func(i int) string { return pkg.Papers[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	if err := add("runs", "SELECT COUNT(*) FROM practice_runs WHERE id=?",
		collect(len(pkg.Runs), func(i int) string { return pkg.Runs[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	{
		var total int64
		for _, rec := range pkg.Responses {
			n, err := existsCount("SELECT COUNT(*) FROM practice_responses WHERE run_id=? AND position=?", rec.RunID, rec.Position)
			if err != nil {
				return nil, 0, err
			}
			total += n
		}
		conflicts["responses"] = total
	}
	if err := add("assignments", "SELECT COUNT(*) FROM assignments WHERE id=?",
		collect(len(pkg.Assignments), func(i int) string { return pkg.Assignments[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	if err := add("targets", "SELECT COUNT(*) FROM assignment_targets WHERE id=?",
		collect(len(pkg.Targets), func(i int) string { return pkg.Targets[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	if err := add("dailyPlans", "SELECT COUNT(*) FROM daily_review_plans WHERE id=?",
		collect(len(pkg.DailyPlans), func(i int) string { return pkg.DailyPlans[i].ID }),
		func(id string) []any { return []any{id} }); err != nil {
		return nil, 0, err
	}
	{
		var total int64
		for _, rec := range pkg.MediaOverrides {
			n, err := existsCount("SELECT COUNT(*) FROM media_overrides WHERE user_id=? AND text=? AND speed=?",
				owner, normalizedMediaText(rec.Text), rec.Speed)
			if err != nil {
				return nil, 0, err
			}
			total += n
		}
		conflicts["mediaOverrides"] = total
		blocking = total
	}
	return conflicts, blocking, nil
}

func (svc *familyBackupService) previewFamilyRestore(w http.ResponseWriter, r *http.Request) {
	owner, ok := svc.backupV2Owner(w, r)
	if !ok {
		return
	}
	data, ok := readBackupV2Body(w, r)
	if !ok {
		return
	}
	pkg, err := parseFamilyBackupZip(data)
	if err != nil {
		var issue backupIssue
		if errors.As(err, &issue) {
			http.Error(w, issue.text, issue.status)
			return
		}
		http.Error(w, "备份无效；未恢复任何数据", http.StatusBadRequest)
		return
	}
	digestSum := sha256.Sum256(data)
	digest := hex.EncodeToString(digestSum[:])
	conflicts, blocking, err := svc.summarizePreview(owner, pkg)
	if err != nil {
		http.Error(w, "无法读取现有数据以生成恢复预览", http.StatusInternalServerError)
		return
	}
	now := svc.now()
	token := randomID()
	svc.mu.Lock()
	for key, existing := range svc.tokens {
		if now.After(existing.ExpiresAt) {
			delete(svc.tokens, key)
		}
	}
	svc.tokens[token] = backupRestoreToken{Owner: owner, Digest: digest, ExpiresAt: now.Add(backupV2TokenTTL)}
	svc.mu.Unlock()
	writeJSON(w, http.StatusOK, backupPreviewResponse{
		Token:             token,
		Digest:            digest,
		Format:            pkg.Manifest.Format,
		Version:           pkg.Manifest.Version,
		ExportedAt:        pkg.Manifest.ExportedAt,
		Timezone:          pkg.Manifest.Timezone,
		ExpiresAt:         now.Add(backupV2TokenTTL).UTC().Format(time.RFC3339Nano),
		Counts:            backupV2Counts(pkg),
		Conflicts:         conflicts,
		BlockingConflicts: blocking,
		NonMigratable:     0,
	})
}

// ---------------- apply ----------------

type backupRestoreResult struct {
	Status     string           `json:"status"`
	Digest     string           `json:"digest"`
	Counts     map[string]int64 `json:"counts"`
	ExportedAt string           `json:"exportedAt"`
	Timezone   string           `json:"timezone"`
}

func backupV2ReceiptID(digest string) string { return "backup-v2:" + digest }

func (svc *familyBackupService) applyFamilyRestore(w http.ResponseWriter, r *http.Request) {
	owner, ok := svc.backupV2Owner(w, r)
	if !ok {
		return
	}
	data, ok := readBackupV2Body(w, r)
	if !ok {
		return
	}
	digestSum := sha256.Sum256(data)
	digest := hex.EncodeToString(digestSum[:])
	receiptID := backupV2ReceiptID(digest)

	// 幂等重放：已有回执直接返回同一结果（断线重试 apply 不重复写入）。
	var existingBody string
	err := svc.store.QueryRow("SELECT body FROM import_requests WHERE owner=? AND request_id=?", owner, receiptID).Scan(&existingBody)
	if err == nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(existingBody))
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "无法读取恢复回执", http.StatusInternalServerError)
		return
	}

	tokenStr := strings.TrimSpace(r.Header.Get("X-Backup-Restore-Token"))
	svc.mu.Lock()
	tok, tokenOK := svc.tokens[tokenStr]
	svc.mu.Unlock()
	if tokenStr == "" || !tokenOK {
		http.Error(w, "恢复令牌无效，请重新预览备份", http.StatusForbidden)
		return
	}
	if tok.Owner != owner {
		http.Error(w, "恢复令牌不属于当前账号", http.StatusForbidden)
		return
	}
	if svc.now().After(tok.ExpiresAt) {
		svc.mu.Lock()
		delete(svc.tokens, tokenStr)
		svc.mu.Unlock()
		http.Error(w, "恢复令牌已过期，请重新预览备份", http.StatusGone)
		return
	}
	if tok.Digest != digest {
		http.Error(w, "恢复令牌与备份文件不匹配，请重新预览", http.StatusForbidden)
		return
	}

	pkg, err := parseFamilyBackupZip(data)
	if err != nil {
		var issue backupIssue
		if errors.As(err, &issue) {
			http.Error(w, issue.text, issue.status)
			return
		}
		http.Error(w, "备份无效；未恢复任何数据", http.StatusBadRequest)
		return
	}
	pkg.Digest = digest

	svc.store.writerMutex().Lock()
	defer svc.store.writerMutex().Unlock()

	// 写锁内复核回执（并发重复 apply 时第二笔直接重放首笔结果）。
	tx, err := svc.store.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "恢复失败", http.StatusInternalServerError)
		return
	}
	committed := false
	var installedFiles []string
	cleanupFiles := func() {
		for _, filename := range installedFiles {
			_ = os.Remove(filename)
			_ = os.Remove(filename + ".part")
		}
	}
	defer func() {
		if !committed {
			tx.Rollback()
			cleanupFiles()
		}
	}()
	var replayBody string
	err = tx.QueryRowContext(r.Context(), "SELECT body FROM import_requests WHERE owner=? AND request_id=?", owner, receiptID).Scan(&replayBody)
	if err == nil {
		tx.Rollback()
		committed = true // 已提交过，禁止 defer 再删文件（此处尚未安装文件）
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(replayBody))
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "无法读取恢复回执", http.StatusInternalServerError)
		return
	}
	// 阻塞性冲突：目标账号已有同文本同语速自定义录音时整批拒绝（不覆盖、不跳过）。
	for _, rec := range pkg.MediaOverrides {
		var n int
		if err := tx.QueryRowContext(r.Context(),
			"SELECT COUNT(*) FROM media_overrides WHERE user_id=? AND text=? AND speed=?",
			owner, normalizedMediaText(rec.Text), rec.Speed).Scan(&n); err != nil {
			http.Error(w, "恢复失败", http.StatusInternalServerError)
			return
		}
		if n > 0 {
			http.Error(w, "备份与现有自定义录音冲突；未恢复任何数据", http.StatusConflict)
			return
		}
	}

	if svc.media != nil && len(pkg.MediaOverrides) > 0 {
		if err := os.MkdirAll(filepath.Join(svc.media.directory, "audio"), 0700); err != nil {
			http.Error(w, "恢复失败", http.StatusInternalServerError)
			return
		}
	}
	// 生成全量 ID 映射（含媒体的新确定性 ID 在安装阶段计算）。
	idMap := restoreIDMap{}
	fill := func(kind string, ids []string) {
		m := map[string]string{}
		for _, old := range ids {
			m[old] = randomID()
		}
		idMap[kind] = m
	}
	fill("learner", func() []string {
		ids := []string{}
		for _, r := range pkg.Learners {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("course", func() []string {
		ids := []string{}
		for _, r := range pkg.Courses {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("section", func() []string {
		ids := []string{}
		for _, r := range pkg.Sections {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("collection", func() []string {
		ids := []string{}
		for _, r := range pkg.Collections {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("card", func() []string {
		ids := []string{}
		for _, r := range pkg.Cards {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("attempt", func() []string {
		ids := []string{}
		for _, r := range pkg.Attempts {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("paper", func() []string {
		ids := []string{}
		for _, r := range pkg.Papers {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("run", func() []string {
		ids := []string{}
		for _, r := range pkg.Runs {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("assignment", func() []string {
		ids := []string{}
		for _, r := range pkg.Assignments {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("target", func() []string {
		ids := []string{}
		for _, r := range pkg.Targets {
			ids = append(ids, r.ID)
		}
		return ids
	}())
	fill("dailyPlan", func() []string {
		ids := []string{}
		for _, r := range pkg.DailyPlans {
			ids = append(ids, r.ID)
		}
		return ids
	}())

	// 预计算全部重映射后的实体（纯变换，尚未写库）。
	resolveOrErr := func(kind, old string, optional bool, what string) (string, error) {
		v, err := idMap.resolve(kind, old, optional)
		if err != nil {
			return "", fmt.Errorf("%s: %w", what, err)
		}
		return v, nil
	}
	remapCard := func(card Card) (Card, error) {
		out := card
		newID, err := resolveOrErr("card", card.ID, false, "card")
		if err != nil {
			return out, err
		}
		out.ID = newID
		collID, err := resolveOrErr("collection", card.CollectionID, true, "card collection")
		if err != nil {
			return out, err
		}
		out.CollectionID = collID
		out.Restore = false
		return out, nil
	}

	type remappedMedia struct {
		record  backupMediaRecord
		media   Media
		content []byte
	}
	var remappedMediaList []remappedMedia
	// 媒体文件在 DB 提交前安装到内容寻址目标路径（新账号确定性 ID）；失败清理本次新增文件。
	if len(pkg.MediaOverrides) > 0 {
		if svc.media == nil {
			http.Error(w, "恢复失败", http.StatusInternalServerError)
			return
		}
		for _, rec := range pkg.MediaOverrides {
			content := pkg.MediaFiles[rec.SHA256]
			text := normalizedMediaText(rec.Text)
			newMediaID := uploadMediaID(owner, text, rec.Speed)
			voice := rec.Voice
			if voice == "" {
				voice = "手动录音"
			}
			media := Media{
				ID: newMediaID, Scope: "personal", Text: text, Speed: rec.Speed, Voice: voice,
				Source: "upload", Format: rec.Format, Status: "ready",
				SHA256: rec.SHA256, Bytes: len(content),
				URL: "/api/media/" + newMediaID + "/file?rev=" + rec.SHA256,
			}
			target := svc.media.filename(media)
			if existing, err := os.ReadFile(target); err == nil {
				sum := sha256.Sum256(existing)
				if hex.EncodeToString(sum[:]) != rec.SHA256 {
					http.Error(w, "恢复失败：目标录音文件冲突", http.StatusInternalServerError)
					return
				}
				// 文件已存在（既存）不得在失败时删除：不计入 installedFiles。
			} else {
				if err := os.WriteFile(target+".part", content, 0600); err != nil {
					http.Error(w, "恢复失败", http.StatusInternalServerError)
					return
				}
				if err := os.Rename(target+".part", target); err != nil {
					_ = os.Remove(target + ".part")
					http.Error(w, "恢复失败", http.StatusInternalServerError)
					return
				}
				installedFiles = append(installedFiles, target)
			}
			remappedMediaList = append(remappedMediaList, remappedMedia{record: rec, media: media, content: content})
		}
	}

	failConflictOr500 := func(err error) {
		if errors.Is(err, errAttemptConflict) || strings.Contains(err.Error(), "UNIQUE constraint") || strings.Contains(err.Error(), "constraint failed") {
			http.Error(w, "备份与现有数据冲突；未恢复任何数据", http.StatusConflict)
			return
		}
		http.Error(w, "恢复失败", http.StatusInternalServerError)
	}

	// 依赖顺序写入：learners → courses → sections → collections → cards → attempts →
	// papers → runs → responses → assignments → targets → review plans → media overrides。
	for _, rec := range pkg.Learners {
		newID, err := resolveOrErr("learner", rec.ID, false, "learner")
		if err != nil {
			failConflictOr500(err)
			return
		}
		archived := 0
		if rec.Archived {
			archived = 1
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)`, newID, owner, rec.Name, rec.AvatarOrColor, rec.RoleType, archived, rec.CreatedAt, rec.UpdatedAt); err != nil {
			failConflictOr500(err)
			return
		}
	}
	insertRecord := func(kind, oldID string, value any, mapKind string) bool {
		newID, err := idMap.resolve(mapKind, oldID, false)
		if err != nil {
			failConflictOr500(err)
			return false
		}
		body, _ := json.Marshal(value)
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)", owner, kind, newID, string(body)); err != nil {
			failConflictOr500(err)
			return false
		}
		// R13 v2 + 小尾巴二：恢复新增的 courses/sections/collections/cards 同事务发变更（attempts 走 insertAttemptTx）。
		if _, _, err := recordSyncChangeTx(r.Context(), tx, owner, kind, newID, body, ""); err != nil {
			failConflictOr500(err)
			return false
		}
		return true
	}
	for _, rec := range pkg.Courses {
		v := rec
		v.ID = idMap["course"][rec.ID]
		v.Restore = false
		if !insertRecord("courses", rec.ID, v, "course") {
			return
		}
	}
	for _, rec := range pkg.Sections {
		v := rec
		v.ID = idMap["section"][rec.ID]
		v.CourseID = idMap["course"][rec.CourseID]
		v.Restore = false
		if !insertRecord("course_sections", rec.ID, v, "section") {
			return
		}
	}
	for _, rec := range pkg.Collections {
		v := rec
		v.ID = idMap["collection"][rec.ID]
		if rec.CourseSectionID != "" {
			v.CourseSectionID = idMap["section"][rec.CourseSectionID]
		}
		v.Restore = false
		if !insertRecord("collections", rec.ID, v, "collection") {
			return
		}
	}
	remappedCardsByOld := map[string]Card{}
	for _, rec := range pkg.Cards {
		v, err := remapCard(rec)
		if err != nil {
			failConflictOr500(err)
			return
		}
		remappedCardsByOld[rec.ID] = v
		if !insertRecord("cards", rec.ID, v, "card") {
			return
		}
	}
	for _, rec := range pkg.Attempts {
		att := rec
		att.ID = idMap["attempt"][rec.ID]
		att.CardID = idMap["card"][rec.CardID]
		att.LearnerID = idMap["learner"][rec.LearnerID]
		if err := restoreAttemptResult(remappedCardsByOld[rec.CardID], &att); err != nil {
			http.Error(w, "备份答题结果或版本无效；未恢复任何数据", http.StatusBadRequest)
			return
		}
		// attempts 必须走统一双写入口并尊重其冲突语义（同内容幂等保留、异内容整批 409）。
		if _, _, err := insertAttemptTx(r.Context(), tx, owner, att); err != nil {
			if errors.Is(err, errAttemptConflict) {
				http.Error(w, "备份含与已有记录冲突的答题记录；未恢复任何数据", http.StatusConflict)
			} else if errors.Is(err, errAttemptLearnerNotFound) {
				http.Error(w, "备份答题记录归属无效；未恢复任何数据", http.StatusConflict)
			} else {
				http.Error(w, "恢复失败", http.StatusInternalServerError)
			}
			return
		}
	}
	for _, rec := range pkg.Papers {
		paper := rec.Body
		if paper.Config.CollectionID != "" {
			paper.Config.CollectionID = idMap["collection"][paper.Config.CollectionID]
		}
		if paper.Config.CollectionIDs != nil {
			ids := make([]string, len(paper.Config.CollectionIDs))
			for i, id := range paper.Config.CollectionIDs {
				ids[i] = idMap["collection"][id]
			}
			paper.Config.CollectionIDs = ids
		}
		if paper.Config.CardIDs != nil {
			ids := make([]string, len(paper.Config.CardIDs))
			for i, id := range paper.Config.CardIDs {
				ids[i] = idMap["card"][id]
			}
			paper.Config.CardIDs = ids
		}
		questions := make([]practicePaperQuestion, len(paper.Questions))
		for i, q := range paper.Questions {
			nq := q
			card, err := remapCard(q.Card)
			if err != nil {
				// 冻结题面快照可能保留与卡片记录不同的 collectionId：仅在包内可解析时重映射，
				// 否则保留快照原有卡片库引用之外的最小修正——清空悬空引用而非文本替换。
				card = q.Card
				card.ID = idMap["card"][q.Card.ID]
				if mapped, ok := idMap["collection"][q.Card.CollectionID]; ok {
					card.CollectionID = mapped
				} else if q.Card.CollectionID != "" {
					card.CollectionID = ""
				}
				card.Restore = false
			}
			nq.Card = card
			questions[i] = nq
		}
		paper.Questions = questions
		body, _ := json.Marshal(paper)
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO practice_papers(id,author_id,body) VALUES(?,?,?)",
			idMap["paper"][rec.ID], owner, string(body)); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, rec := range pkg.Runs {
		positions, _ := json.Marshal(rec.Positions)
		retryOf := ""
		if rec.RetryOf != "" {
			retryOf = idMap["run"][rec.RetryOf]
		}
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO practice_runs(id,paper_id,learner_id,positions,retry_of,updated_at) VALUES(?,?,?,?,?,?)",
			idMap["run"][rec.ID], idMap["paper"][rec.PaperID], idMap["learner"][rec.LearnerID], string(positions), retryOf, rec.UpdatedAt); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, rec := range pkg.Responses {
		body := rec.Body
		if body.AttemptID != "" {
			body.AttemptID = idMap["attempt"][body.AttemptID]
		}
		encoded, _ := json.Marshal(body)
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO practice_responses(run_id,position,body) VALUES(?,?,?)",
			idMap["run"][rec.RunID], rec.Position, string(encoded)); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, rec := range pkg.Assignments {
		collIDs := make([]string, len(rec.CollectionIDs))
		for i, id := range rec.CollectionIDs {
			collIDs[i] = idMap["collection"][id]
		}
		collIDsJSON, _ := json.Marshal(collIDs)
		collNames := rec.CollectionNames
		if collNames == nil {
			collNames = []string{}
		}
		collNamesJSON, _ := json.Marshal(collNames)
		examMode, withdrawn := 0, 0
		if rec.ExamMode {
			examMode = 1
		}
		if rec.Withdrawn {
			withdrawn = 1
		}
		courseID := ""
		if rec.CourseID != "" {
			courseID = idMap["course"][rec.CourseID]
		}
		sectionID := ""
		if rec.CourseSectionID != "" {
			sectionID = idMap["section"][rec.CourseSectionID]
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO assignments(id,owner_id,paper_id,title,course_id,course_section_id,collection_ids,collection_names,due_at,exam_mode,withdrawn,withdrawn_at,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			idMap["assignment"][rec.ID], owner, idMap["paper"][rec.PaperID], rec.Title, courseID, sectionID,
			string(collIDsJSON), string(collNamesJSON), rec.DueAt, examMode, withdrawn, rec.WithdrawnAt, rec.CreatedAt, rec.UpdatedAt); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, rec := range pkg.Targets {
		runID := ""
		if rec.RunID != "" {
			runID = idMap["run"][rec.RunID]
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO assignment_targets(id,assignment_id,owner_id,learner_id,run_id,started_at,completed_at,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?)`,
			idMap["target"][rec.ID], idMap["assignment"][rec.AssignmentID], owner, idMap["learner"][rec.LearnerID],
			runID, rec.StartedAt, rec.CompletedAt, rec.CreatedAt, rec.UpdatedAt); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, rec := range pkg.DailyPlans {
		items := make([]reviewPlanItem, len(rec.Items))
		for i, item := range rec.Items {
			ni := item
			ni.CardID = idMap["card"][item.CardID]
			if item.CollectionID != "" {
				ni.CollectionID = idMap["collection"][item.CollectionID]
			}
			items[i] = ni
		}
		itemsJSON, _ := json.Marshal(items)
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO daily_review_plans(id,owner_id,learner_id,plan_date,scheduler_version,items_json,created_at)
			VALUES(?,?,?,?,?,?,?)`,
			idMap["dailyPlan"][rec.ID], owner, idMap["learner"][rec.LearnerID], rec.PlanDate, rec.SchedulerVersion, string(itemsJSON), rec.CreatedAt); err != nil {
			failConflictOr500(err)
			return
		}
	}
	for _, remapped := range remappedMediaList {
		body, _ := json.Marshal(remapped.media)
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO media(id,body) VALUES(?,?)", remapped.media.ID, string(body)); err != nil {
			failConflictOr500(err)
			return
		}
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO media_access(user_id,media_id) VALUES(?,?)", owner, remapped.media.ID); err != nil {
			failConflictOr500(err)
			return
		}
		if _, err := tx.ExecContext(r.Context(), "INSERT INTO media_overrides(user_id,text,speed,media_id) VALUES(?,?,?,?)",
			owner, remapped.media.Text, remapped.media.Speed, remapped.media.ID); err != nil {
			failConflictOr500(err)
			return
		}
	}
	if pkg.Manifest.Timezone != "" {
		if _, err := tx.ExecContext(r.Context(), "UPDATE users SET timezone=? WHERE id=?", pkg.Manifest.Timezone, owner); err != nil {
			failConflictOr500(err)
			return
		}
	}
	// sync revision 与回执、审计在同一事务（user_records 触发器也会推进，这里显式保证至少推进一次）。
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO sync_revisions(owner,revision) VALUES(?,1)
		ON CONFLICT(owner) DO UPDATE SET revision=revision+1`, owner); err != nil {
		failConflictOr500(err)
		return
	}
	result := backupRestoreResult{
		Status:     "已恢复到当前账号",
		Digest:     digest,
		Counts:     backupV2Counts(pkg),
		ExportedAt: pkg.Manifest.ExportedAt,
		Timezone:   pkg.Manifest.Timezone,
	}
	resultBody, _ := json.Marshal(result)
	if _, err := tx.ExecContext(r.Context(), "INSERT INTO import_requests(owner,request_id,digest,body) VALUES(?,?,?,?)",
		owner, receiptID, digest, string(resultBody)); err != nil {
		failConflictOr500(err)
		return
	}
	if actor, ok := auditActorFromRequest(r); ok {
		if err := insertAuditLogTx(tx, auditEntry{
			Actor:         actor,
			Area:          auditAreaForOwner(owner, actor),
			Module:        "backups",
			Action:        "backup_restore_v2",
			TargetType:    "backup",
			TargetID:      receiptID,
			TargetLabel:   "家庭备份 v2 恢复",
			Summary:       "家庭备份 v2 恢复完成",
			ChangedFields: []string{"learners", "courses", "cards", "attempts", "papers", "assignments", "dailyPlans", "mediaOverrides"},
			Details: map[string]any{
				"digest": digest,
				"counts": backupV2Counts(pkg),
			},
		}); err != nil {
			failConflictOr500(err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		failConflictOr500(err)
		return
	}
	committed = true
	// token 一次性消费：成功后删除，后续重放走回执幂等路径。
	svc.mu.Lock()
	delete(svc.tokens, tokenStr)
	svc.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resultBody)
}

// collect 是 summarizePreview 使用的简单字符串收集辅助（保持调用点可读）。
func collect(n int, get func(int) string) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, get(i))
	}
	return out
}
