package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

type fixtureBuilder struct {
	t        *testing.T
	dir      string
	audioDir string
	db       *sql.DB
}

func newFixture(t *testing.T) *fixtureBuilder {
	t.Helper()
	dir := t.TempDir()
	audioDir := filepath.Join(dir, "audio")
	if err := os.MkdirAll(audioDir, 0755); err != nil {
		t.Fatalf("创建合成 audio 目录失败: %v", err)
	}
	dbPath := filepath.Join(dir, "wordy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("打开合成数据库失败: %v", err)
	}
	schema := `
CREATE TABLE media(id TEXT PRIMARY KEY, body TEXT NOT NULL);
CREATE TABLE media_access(user_id TEXT NOT NULL, media_id TEXT NOT NULL, PRIMARY KEY(user_id, media_id));
CREATE TABLE media_aliases(id TEXT PRIMARY KEY, media_id TEXT NOT NULL);
CREATE TABLE media_overrides(user_id TEXT NOT NULL, text TEXT NOT NULL, speed TEXT NOT NULL, media_id TEXT NOT NULL, PRIMARY KEY(user_id, text, speed));
CREATE TABLE media_file_gc(filename TEXT PRIMARY KEY);
CREATE TABLE media_transcodes(media_id TEXT NOT NULL, wav_sha256 TEXT NOT NULL, state TEXT NOT NULL);
`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		t.Fatalf("初始化合成表结构失败: %v", err)
	}
	return &fixtureBuilder{t: t, dir: dir, audioDir: audioDir, db: db}
}

func (f *fixtureBuilder) close() {
	f.t.Helper()
	if err := f.db.Close(); err != nil {
		f.t.Fatalf("关闭合成数据库失败: %v", err)
	}
}

func (f *fixtureBuilder) addMediaWithFile(rec MediaRecord, payload []byte, writeFile bool) MediaRecord {
	f.t.Helper()
	if len(payload) > 0 && rec.SHA256 == "" {
		sum := sha256.Sum256(payload)
		rec.SHA256 = hex.EncodeToString(sum[:])
		rec.Bytes = len(payload)
	}
	body, err := json.Marshal(rec)
	if err != nil {
		f.t.Fatalf("序列化合成 media 失败: %v", err)
	}
	if _, err := f.db.Exec("INSERT INTO media(id, body) VALUES(?, ?)", rec.ID, string(body)); err != nil {
		f.t.Fatalf("插入合成 media 失败: %v", err)
	}
	if writeFile && rec.expectedFilename() != "" {
		fullPath := filepath.Join(f.audioDir, rec.expectedFilename())
		if err := os.WriteFile(fullPath, payload, 0644); err != nil {
			f.t.Fatalf("写入合成音频文件失败: %v", err)
		}
	}
	return rec
}

func (f *fixtureBuilder) addAccess(userID, mediaID string) {
	f.t.Helper()
	if _, err := f.db.Exec("INSERT INTO media_access(user_id, media_id) VALUES(?, ?)", userID, mediaID); err != nil {
		f.t.Fatalf("插入合成 media_access 失败: %v", err)
	}
}

func (f *fixtureBuilder) addAlias(aliasID, mediaID string) {
	f.t.Helper()
	if _, err := f.db.Exec("INSERT INTO media_aliases(id, media_id) VALUES(?, ?)", aliasID, mediaID); err != nil {
		f.t.Fatalf("插入合成 media_aliases 失败: %v", err)
	}
}

func (f *fixtureBuilder) addOverride(userID, text, speed, mediaID string) {
	f.t.Helper()
	if _, err := f.db.Exec("INSERT INTO media_overrides(user_id, text, speed, media_id) VALUES(?, ?, ?, ?)", userID, text, speed, mediaID); err != nil {
		f.t.Fatalf("插入合成 media_overrides 失败: %v", err)
	}
}

func TestCollectSnapshotReadOnlyAndRedacted(t *testing.T) {
	fx := newFixture(t)
	secretText := "synthetic-secret-phrase-001"
	secretUser := "synthetic-user-alpha"

	sharedPayload := []byte("RIFF-synthetic-wav-normal")
	uploadPayload := []byte("ID3-synthetic-mp3-upload")

	shared := fx.addMediaWithFile(MediaRecord{
		ID:     "media-shared-normal-1",
		Scope:  "shared",
		Text:   secretText,
		Speed:  "normal",
		Source: "kokoro-go",
		Format: "wav",
		Status: "ready",
	}, sharedPayload, true)
	upload := fx.addMediaWithFile(MediaRecord{
		ID:     "media-upload-slow-1",
		Scope:  "personal",
		Text:   secretText,
		Speed:  "slow",
		Source: "upload",
		Format: "mp3",
		Status: "ready",
	}, uploadPayload, true)

	fx.addAccess(secretUser, shared.ID)
	fx.addAccess(secretUser, upload.ID)
	fx.addAlias("legacy-id-001", shared.ID)
	fx.addOverride(secretUser, secretText, "slow", upload.ID)
	fx.close()

	// 将数据库文件设为只读，验证工具不会触发任何写入
	dbPath := filepath.Join(fx.dir, "wordy.db")
	if err := os.Chmod(dbPath, 0444); err != nil {
		t.Fatalf("设置只读权限失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dbPath, 0644) })

	beforeDBHash, _, err := hashFile(dbPath)
	if err != nil {
		t.Fatalf("计算 DB 哈希失败: %v", err)
	}

	snap, err := CollectSnapshot(fx.dir, "")
	if err != nil {
		t.Fatalf("采集只读快照失败: %v", err)
	}

	afterDBHash, _, err := hashFile(dbPath)
	if err != nil {
		t.Fatalf("再次计算 DB 哈希失败: %v", err)
	}
	if beforeDBHash != afterDBHash {
		t.Fatalf("只读采集修改了数据库内容")
	}

	// 验证脱敏：序列化后的 JSON 不应包含原始文本或原始用户 ID
	rawJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("序列化快照失败: %v", err)
	}
	if strings.Contains(string(rawJSON), secretText) {
		t.Fatalf("快照 JSON 泄露了原始文本")
	}
	if strings.Contains(string(rawJSON), secretUser) {
		t.Fatalf("快照 JSON 泄露了原始用户 ID")
	}

	// 验证基础统计与磁盘校验
	if snap.Summary.MediaCount != 2 || snap.Summary.UploadCount != 1 || snap.Summary.AliasCount != 1 || snap.Summary.OverrideCount != 1 {
		t.Fatalf("汇总统计不符: %+v", snap.Summary)
	}
	if snap.Summary.VerifiedDiskFileCount != 2 {
		t.Fatalf("期望 2 个磁盘文件校验通过，实际 %d", snap.Summary.VerifiedDiskFileCount)
	}
	if snap.Media[shared.ID].DiskState != "ok" || snap.Media[upload.ID].DiskState != "ok" {
		t.Fatalf("磁盘状态应为 ok: shared=%s upload=%s", snap.Media[shared.ID].DiskState, snap.Media[upload.ID].DiskState)
	}
	if len(snap.Uploads[upload.ID].OverrideOwners) != 1 || len(snap.Uploads[upload.ID].AccessOwners) != 1 {
		t.Fatalf("上传录音 owner/访问关系不正确: %+v", snap.Uploads[upload.ID])
	}
}

func TestCollectSnapshotDetectsAnomalies(t *testing.T) {
	fx := newFixture(t)

	// 1. 磁盘缺失文件
	fx.addMediaWithFile(MediaRecord{
		ID:     "media-missing",
		Scope:  "shared",
		Text:   "synthetic missing",
		Speed:  "normal",
		Source: "kokoro-go",
		Format: "wav",
		Status: "ready",
	}, []byte("missing-content"), false)

	// 2. 磁盘哈希不匹配（写入不同内容但保持相同长度）
	corrupt := fx.addMediaWithFile(MediaRecord{
		ID:     "media-corrupt",
		Scope:  "shared",
		Text:   "synthetic corrupt",
		Speed:  "slow",
		Source: "kokoro-go",
		Format: "wav",
		Status: "ready",
	}, []byte("AAAA1111"), true)
	if err := os.WriteFile(filepath.Join(fx.audioDir, corrupt.expectedFilename()), []byte("BBBB2222"), 0644); err != nil {
		t.Fatalf("篡改合成音频文件失败: %v", err)
	}

	// 3. 孤儿音频文件
	if err := os.WriteFile(filepath.Join(fx.audioDir, "orphan-0000.wav"), []byte("orphan"), 0644); err != nil {
		t.Fatalf("写入孤儿音频失败: %v", err)
	}

	// 4. 悬空别名
	fx.addAlias("alias-dangling", "non-existent-media")

	// 5. 上传录音：多 owner 访问 + 缺少 override；以及另一条有 override 但无 access
	upMulti := fx.addMediaWithFile(MediaRecord{
		ID:     "upload-multi-owner",
		Scope:  "personal",
		Text:   "synthetic multi",
		Speed:  "normal",
		Source: "upload",
		Format: "mp3",
		Status: "ready",
	}, []byte("upload-multi-bytes"), true)
	fx.addAccess("user-a", upMulti.ID)
	fx.addAccess("user-b", upMulti.ID)

	upNoAccess := fx.addMediaWithFile(MediaRecord{
		ID:     "upload-no-access",
		Scope:  "personal",
		Text:   "synthetic no access",
		Speed:  "slow",
		Source: "upload",
		Format: "mp3",
		Status: "ready",
	}, []byte("upload-no-access-bytes"), true)
	fx.addOverride("user-c", "synthetic no access", "slow", upNoAccess.ID)

	fx.close()

	snap, err := CollectSnapshot(fx.dir, "")
	if err != nil {
		t.Fatalf("采集异常夹具快照失败: %v", err)
	}

	if len(snap.Anomalies.MissingAudioFiles) != 1 || snap.Anomalies.MissingAudioFiles[0] != "media-missing" {
		t.Fatalf("未正确检出缺失音频: %+v", snap.Anomalies.MissingAudioFiles)
	}
	if len(snap.Anomalies.HashMismatchedFiles) != 1 || snap.Anomalies.HashMismatchedFiles[0] != "media-corrupt" {
		t.Fatalf("未正确检出哈希不匹配: %+v", snap.Anomalies.HashMismatchedFiles)
	}
	if len(snap.Anomalies.OrphanAudioFiles) != 1 || snap.Anomalies.OrphanAudioFiles[0] != "orphan-0000.wav" {
		t.Fatalf("未正确检出孤儿文件: %+v", snap.Anomalies.OrphanAudioFiles)
	}
	if len(snap.Anomalies.DanglingAliases) != 1 {
		t.Fatalf("未正确检出悬空别名: %+v", snap.Anomalies.DanglingAliases)
	}
	if len(snap.Anomalies.MultiOwnerUploads) != 1 || snap.Anomalies.MultiOwnerUploads[0] != "upload-multi-owner" {
		t.Fatalf("未正确检出多 owner 上传录音: %+v", snap.Anomalies.MultiOwnerUploads)
	}
	if len(snap.Anomalies.UploadWithoutOverride) != 1 || snap.Anomalies.UploadWithoutOverride[0] != "upload-multi-owner" {
		t.Fatalf("未正确检出无 override 的上传录音: %+v", snap.Anomalies.UploadWithoutOverride)
	}
	if len(snap.Anomalies.OverrideWithoutAccess) != 1 {
		t.Fatalf("未正确检出缺少 access 的 override: %+v", snap.Anomalies.OverrideWithoutAccess)
	}
}

func TestCompareSnapshotsAndCLI(t *testing.T) {
	// 构造 before 夹具
	beforeFx := newFixture(t)
	sharedBefore := beforeFx.addMediaWithFile(MediaRecord{
		ID:     "media-shared-1",
		Scope:  "shared",
		Text:   "synthetic word one",
		Speed:  "normal",
		Source: "kokoro-go",
		Format: "wav",
		Status: "ready",
	}, []byte("wav-v1"), true)
	uploadBefore := beforeFx.addMediaWithFile(MediaRecord{
		ID:     "media-upload-1",
		Scope:  "personal",
		Text:   "synthetic word two",
		Speed:  "slow",
		Source: "upload",
		Format: "mp3",
		Status: "ready",
	}, []byte("mp3-v1"), true)
	beforeFx.addAlias("legacy-1", sharedBefore.ID)
	beforeFx.addAccess("user-1", uploadBefore.ID)
	beforeFx.addOverride("user-1", "synthetic word two", "slow", uploadBefore.ID)
	beforeFx.close()

	// 构造 after 夹具：模拟 WAV->MP3 升级、别名重定向、上传录音覆盖 owner 变更、新增媒体
	afterFx := newFixture(t)
	sharedAfter := afterFx.addMediaWithFile(MediaRecord{
		ID:     "media-shared-1",
		Scope:  "shared",
		Text:   "synthetic word one",
		Speed:  "normal",
		Source: "kokoro-go",
		Format: "mp3",
		Status: "ready",
	}, []byte("mp3-transcoded-v2"), true)
	afterFx.addMediaWithFile(MediaRecord{
		ID:     "media-shared-2",
		Scope:  "shared",
		Text:   "synthetic word three",
		Speed:  "slow",
		Source: "kokoro-go",
		Format: "mp3",
		Status: "ready",
	}, []byte("mp3-new-slow"), true)
	uploadAfter := afterFx.addMediaWithFile(MediaRecord{
		ID:     "media-upload-1",
		Scope:  "personal",
		Text:   "synthetic word two",
		Speed:  "slow",
		Source: "upload",
		Format: "mp3",
		Status: "ready",
	}, []byte("mp3-v1"), true)
	afterFx.addAlias("legacy-1", "media-shared-2")
	afterFx.addAccess("user-1", uploadAfter.ID)
	afterFx.addAccess("user-2", uploadAfter.ID)
	afterFx.addOverride("user-1", "synthetic word two", "slow", uploadAfter.ID)
	_ = sharedAfter
	afterFx.close()

	// 通过 CLI 先导出 before 快照，再与 after 目录做 compare
	snapFile := filepath.Join(t.TempDir(), "before.json")
	var out, errOut bytes.Buffer
	if code := runCLI([]string{"snapshot", "--data", beforeFx.dir, "--out", snapFile}, &out, &errOut); code != 0 {
		t.Fatalf("snapshot CLI 失败 (code=%d): %s", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code := runCLI([]string{"compare", "--before", snapFile, "--after", afterFx.dir, "--fail-on-diff"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("期望 --fail-on-diff 返回 1，实际 %d (stderr=%s)", code, errOut.String())
	}

	var diff DiffReport
	if err := json.Unmarshal(out.Bytes(), &diff); err != nil {
		t.Fatalf("解析 compare 输出 JSON 失败: %v", err)
	}
	if diff.Equal {
		t.Fatalf("期望检测到差异")
	}
	if diff.Summary.MediaAdded != 1 || diff.Summary.MediaChanged != 1 {
		t.Fatalf("媒体差异计数不符: %+v", diff.Summary)
	}
	if diff.Summary.AliasChanged != 1 {
		t.Fatalf("别名变更计数不符: %+v", diff.Summary)
	}
	if diff.Summary.UploadChanged != 1 {
		t.Fatalf("上传录音变更计数不符: %+v", diff.Summary)
	}
}
