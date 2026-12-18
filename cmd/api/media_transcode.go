package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const transcodeDelay = 2 * time.Second
const retiredWAVGrace = 5 * time.Minute

// 转码状态机（R12）：pending ->（失败退避后仍 pending）-> permanent_failed / retired。
// 失败退避序列 1/5/15/60 分钟，最多 5 次尝试；坏 WAV（校验/哈希不符）直接 permanent_failed，
// 管理员手动重试把 attempts 清零并置回 pending。
const transcodeMaxAttempts = 5

var transcodeBackoff = []time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	60 * time.Minute,
}

// errInvalidTranscodeSource 表示 WAV 源本身无效（校验失败/哈希不符/尺寸不符），直接永久失败不再自动重试。
var errInvalidTranscodeSource = errors.New("WAV 转码源无效")

type transcodeTask struct {
	id       string
	wavSHA   string
	state    string
	attempts int
}

func (service *mediaService) queueTranscode(media Media) error {
	tx, err := service.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := storeTranscodedMedia(tx, media); err != nil {
		return err
	}
	due := time.Now().Add(transcodeDelay).UnixMilli()
	if _, err := tx.Exec(`INSERT INTO media_transcodes(media_id,wav_sha256,state,due,next_due,attempts,last_error) VALUES(?,?,'pending',?,?,0,'')
ON CONFLICT(media_id,wav_sha256) DO UPDATE SET state='pending',due=excluded.due,next_due=excluded.next_due,attempts=0,last_error=''`,
		media.ID, media.SHA256, due, due); err != nil {
		return err
	}
	return tx.Commit()
}

func storeTranscodedMedia(tx *sql.Tx, media Media) error {
	body, err := json.Marshal(media)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO media(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", media.ID, string(body))
	return err
}

func (service *mediaService) retainsWAV(id, sha string, now time.Time) bool {
	var exists int
	return service.store.QueryRow(`SELECT 1 FROM media_transcodes
WHERE media_id=? AND wav_sha256=? AND state='retired' AND due>?`,
		id, sha, now.UnixMilli()).Scan(&exists) == nil
}

func (service *mediaService) runTranscodes(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := service.runTranscodeTask(ctx, now); err != nil && ctx.Err() == nil {
				log.Printf("Audio transcoding: %v", err)
			}
		}
	}
}

func (service *mediaService) runTranscodeTask(ctx context.Context, now time.Time) error {
	var job transcodeTask
	err := service.store.QueryRowContext(ctx, `SELECT media_id,wav_sha256,state,attempts FROM media_transcodes
WHERE next_due<=? AND (state='retired' OR (state='pending' AND ?))
ORDER BY next_due LIMIT 1`, now.UnixMilli(), service.mp3GenerationEnabled()).Scan(&job.id, &job.wavSHA, &job.state, &job.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if job.state == "retired" {
		return service.removeRetiredWAV(job)
	}
	err = service.transcode(ctx, job)
	if err == nil || ctx.Err() != nil {
		return err
	}
	// 失败计数与退避在同一 UPDATE 内推进；父 Context 已取消时不计数（停机不算失败）。
	newAttempts := job.attempts + 1
	failedAt := time.Now()
	state := "pending"
	nextDue := failedAt
	if errors.Is(err, errInvalidTranscodeSource) || newAttempts >= transcodeMaxAttempts {
		state = "permanent_failed"
		nextDue = failedAt
	} else {
		nextDue = failedAt.Add(transcodeBackoff[newAttempts-1])
	}
	_, retryErr := service.store.ExecContext(ctx, `UPDATE media_transcodes
SET attempts=?,last_error=?,next_due=?,due=?,state=?
WHERE media_id=? AND wav_sha256=? AND state='pending'`,
		newAttempts, truncateTranscodeError(err.Error()), nextDue.UnixMilli(), nextDue.UnixMilli(), state,
		job.id, job.wavSHA)
	return errors.Join(err, retryErr)
}

func truncateTranscodeError(text string) string {
	runes := []rune(text)
	if len(runes) > 500 {
		return string(runes[:500])
	}
	return text
}

// retryTranscode 为管理员手动重试：清零失败计数并立即置回 pending。
// wavSHA 非空时只重置该 SHA 的任务；retired（已转码成功待清理）不予复活。
func (service *mediaService) retryTranscode(mediaID, wavSHA string) (int64, error) {
	now := time.Now().UnixMilli()
	query := `UPDATE media_transcodes SET state='pending',attempts=0,last_error='',next_due=?,due=?
WHERE media_id=? AND state IN ('pending','permanent_failed')`
	args := []any{now, now, mediaID}
	if wavSHA != "" {
		query += " AND wav_sha256=?"
		args = append(args, wavSHA)
	}
	result, err := service.store.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// transcodeAdminRoutes 注册管理员转码手动重试端点（仅挂载于管理员 mux，另校验 admin 上下文）。
func (service *mediaService) transcodeAdminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/admin/media/transcodes/{id}/retry", func(w http.ResponseWriter, r *http.Request) {
		if currentAdmin(r) == nil {
			http.Error(w, "需要平台管理员权限", http.StatusForbidden)
			return
		}
		n, err := service.retryTranscode(r.PathValue("id"), r.URL.Query().Get("wav"))
		if err != nil {
			http.Error(w, "转码重试失败", 500)
			return
		}
		if n == 0 {
			http.Error(w, "转码任务不存在或不可重试", 404)
			return
		}
		writeJSON(w, 200, map[string]any{"reset": n, "mediaId": r.PathValue("id")})
	})
}

func (service *mediaService) currentWAV(job transcodeTask) (Media, bool, error) {
	var source Media
	err := service.store.get("media", job.id, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return source, false, nil
	}
	return source, source.Status == "ready" && source.fileFormat() == "wav" && source.SHA256 == job.wavSHA, err
}

// encodeFile 文件化转码入口：优先文件编码器（生产 FFmpeg 文件参数）；
// 无文件编码器但有旧 encode 时以有界读取桥接（兼容既有注入与旧调用点签名）。
func (service *mediaService) encodeFile(ctx context.Context, inputPath, outputPath string) error {
	ctx, cancel := context.WithTimeout(ctx, encodeFileTimeout)
	defer cancel()
	if service.encodeFileFn != nil {
		return service.encodeFileFn(ctx, inputPath, outputPath)
	}
	if service.encode == nil {
		return errors.New("MP3 encoder unavailable")
	}
	file, err := os.Open(inputPath)
	if err != nil {
		return err
	}
	defer file.Close()
	var buf bytes.Buffer
	if _, err := copyBounded(&buf, file, audioFileLimit); err != nil {
		return err
	}
	mp3, err := service.encode(ctx, buf.Bytes())
	if err != nil {
		return err
	}
	if int64(len(mp3)) > transcodeOutputLimit {
		return fmt.Errorf("encoder output exceeds %d bytes", transcodeOutputLimit)
	}
	return os.WriteFile(outputPath, mp3, 0600)
}

func (service *mediaService) transcode(ctx context.Context, job transcodeTask) error {
	source, current, err := service.currentWAV(job)
	if err != nil {
		return err
	}
	if !current {
		return service.removeRetiredWAV(job)
	}
	inputPath := service.filename(source)
	info, err := os.Stat(inputPath)
	if err != nil {
		return err
	}
	if info.Size() != int64(source.Bytes) || info.Size() > audioFileLimit {
		return fmt.Errorf("%w: WAV transcode source has the wrong size", errInvalidTranscodeSource)
	}
	// 流式校验 WAV（不整读入内存）；失败即永久失败，不进入编码器。
	wavSHA, _, err := validateWAVFile(inputPath)
	if err != nil {
		return err
	}
	if wavSHA != source.SHA256 {
		return fmt.Errorf("%w: WAV transcode source hash mismatch", errInvalidTranscodeSource)
	}
	// 输出先写同目录临时文件，校验 + fsync 后原子安装为内容寻址文件名，再开事务。
	tmpFile, err := os.CreateTemp(filepath.Dir(inputPath), "transcode-*.mp3")
	if err != nil {
		return err
	}
	tmpOutput := tmpFile.Name()
	tmpFile.Close()
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(tmpOutput)
		}
	}()
	if err := service.encodeFile(ctx, inputPath, tmpOutput); err != nil {
		return err
	}
	outInfo, err := os.Stat(tmpOutput)
	if err != nil {
		return err
	}
	if outInfo.Size() == 0 || outInfo.Size() > transcodeOutputLimit {
		return fmt.Errorf("encoder output size %d exceeds limit %d", outInfo.Size(), transcodeOutputLimit)
	}
	mp3SHA, mp3Size, err := validateMP3File(tmpOutput)
	if err != nil {
		return fmt.Errorf("encoder returned invalid MP3: %w", err)
	}
	if syncFile, err := os.OpenFile(tmpOutput, os.O_RDWR, 0600); err == nil {
		_ = syncFile.Sync()
		_ = syncFile.Close()
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	source, current, err = service.currentWAV(job)
	if err != nil || !current {
		return err
	}
	recording := source
	recording.Format = "mp3"
	recording.SHA256 = mp3SHA
	recording.Bytes = int(mp3Size)
	recording.Status = "ready"
	recording.Error = ""
	recording.RetryAfter = 0
	recording.URL = "/api/media/" + recording.ID + "/file?rev=" + recording.SHA256
	if err := os.Rename(tmpOutput, service.filename(recording)); err != nil {
		return err
	}
	installed = true
	tx, err := service.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := storeTranscodedMedia(tx, recording); err != nil {
		return err
	}
	graceDue := time.Now().Add(retiredWAVGrace).UnixMilli()
	if _, err := tx.Exec(`UPDATE media_transcodes SET state='retired',due=?,next_due=?,last_error=''
WHERE media_id=? AND wav_sha256=? AND state='pending'`,
		graceDue, graceDue, job.id, job.wavSHA); err != nil {
		return err
	}
	return tx.Commit()
}

func (service *mediaService) removeRetiredWAV(job transcodeTask) error {
	service.mu.Lock()
	defer service.mu.Unlock()
	_, current, err := service.currentWAV(job)
	if err != nil {
		return err
	}
	if !current {
		filename := service.filename(Media{ID: job.id, SHA256: job.wavSHA})
		if err := os.Remove(filename); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_, err = service.store.Exec("DELETE FROM media_transcodes WHERE media_id=? AND wav_sha256=? AND state=?", job.id, job.wavSHA, job.state)
	return err
}
