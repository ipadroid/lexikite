package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite"
)

// MediaRecord 对应 media 表中的 JSON 结构（只读解析用，不依赖 cmd/api 内部类型）
type MediaRecord struct {
	Scope  string `json:"scope,omitempty"`
	ID     string `json:"id"`
	Text   string `json:"text"`
	Speed  string `json:"speed"`
	Voice  string `json:"voice"`
	Source string `json:"source"`
	Format string `json:"format,omitempty"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	URL    string `json:"url,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
}

func (m MediaRecord) fileFormat() string {
	if m.Format == "mp3" {
		return "mp3"
	}
	return "wav"
}

func (m MediaRecord) expectedFilename() string {
	if m.ID == "" || m.SHA256 == "" {
		return ""
	}
	return m.ID + "-" + m.SHA256 + "." + m.fileFormat()
}

// Snapshot 表示单个只读数据目录的音频基线快照（默认脱敏，不包含明文文本与用户 ID）
type Snapshot struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Summary       SnapshotSummary        `json:"summary"`
	Media         map[string]MediaEntry  `json:"media"`
	Aliases       map[string]string      `json:"aliases"`
	Uploads       map[string]UploadEntry `json:"uploads"`
	Overrides     []OverrideEntry        `json:"overrides"`
	Anomalies     AnomalyReport          `json:"anomalies"`
}

// SnapshotSummary 汇总统计信息
type SnapshotSummary struct {
	MediaCount            int            `json:"mediaCount"`
	UploadCount           int            `json:"uploadCount"`
	AliasCount            int            `json:"aliasCount"`
	OverrideCount         int            `json:"overrideCount"`
	AccessGrantCount      int            `json:"accessGrantCount"`
	FileGCCount           int            `json:"fileGcCount"`
	TranscodeByState      map[string]int `json:"transcodeByState,omitempty"`
	MediaByScope          map[string]int `json:"mediaByScope"`
	MediaBySource         map[string]int `json:"mediaBySource"`
	MediaByFormat         map[string]int `json:"mediaByFormat"`
	MediaByStatus         map[string]int `json:"mediaByStatus"`
	MediaBySpeed          map[string]int `json:"mediaBySpeed"`
	AudioDirChecked       bool           `json:"audioDirChecked"`
	DiskAudioFileCount    int            `json:"diskAudioFileCount"`
	VerifiedDiskFileCount int            `json:"verifiedDiskFileCount"`
}

// MediaEntry 单条媒体资源的脱敏基线记录
type MediaEntry struct {
	ID           string   `json:"id"`
	Scope        string   `json:"scope"`
	Source       string   `json:"source"`
	Speed        string   `json:"speed"`
	Format       string   `json:"format"`
	Status       string   `json:"status"`
	TextHash     string   `json:"textHash"`
	SHA256       string   `json:"sha256,omitempty"`
	Bytes        int      `json:"bytes,omitempty"`
	ExpectedFile string   `json:"expectedFile,omitempty"`
	DiskState    string   `json:"diskState"` // unchecked | ok | missing | size_mismatch | hash_mismatch | not_ready
	DiskSHA256   string   `json:"diskSha256,omitempty"`
	DiskBytes    int64    `json:"diskBytes,omitempty"`
	AccessCount  int      `json:"accessCount"`
	AccessOwners []string `json:"accessOwners,omitempty"`
	AliasCount   int      `json:"aliasCount"`
}

// UploadEntry 上传录音的 owner、覆盖与访问关系
type UploadEntry struct {
	MediaID        string   `json:"mediaId"`
	Scope          string   `json:"scope"`
	Speed          string   `json:"speed"`
	Format         string   `json:"format"`
	Status         string   `json:"status"`
	TextHash       string   `json:"textHash"`
	SHA256         string   `json:"sha256,omitempty"`
	DiskState      string   `json:"diskState"`
	OverrideOwners []string `json:"overrideOwners,omitempty"`
	AccessOwners   []string `json:"accessOwners,omitempty"`
}

// OverrideEntry 对应 media_overrides 表的脱敏记录
type OverrideEntry struct {
	UserHash string `json:"userHash"`
	TextHash string `json:"textHash"`
	Speed    string `json:"speed"`
	MediaID  string `json:"mediaId"`
}

// AnomalyReport 单份基线内部的完整性与关系异常
type AnomalyReport struct {
	MissingAudioFiles      []string `json:"missingAudioFiles,omitempty"`
	SizeMismatchedFiles    []string `json:"sizeMismatchedFiles,omitempty"`
	HashMismatchedFiles    []string `json:"hashMismatchedFiles,omitempty"`
	OrphanAudioFiles       []string `json:"orphanAudioFiles,omitempty"`
	DanglingAliases        []string `json:"danglingAliases,omitempty"`
	DanglingAccessMediaIDs []string `json:"danglingAccessMediaIds,omitempty"`
	DanglingOverrides      []string `json:"danglingOverrides,omitempty"`
	NonUploadOverrides     []string `json:"nonUploadOverrides,omitempty"`
	OverrideWithoutAccess  []string `json:"overrideWithoutAccess,omitempty"`
	UploadWithoutOverride  []string `json:"uploadWithoutOverride,omitempty"`
	MultiOwnerUploads      []string `json:"multiOwnerUploads,omitempty"`
}

// DiffReport 两份基线之间的比对结果
type DiffReport struct {
	SchemaVersion   int               `json:"schemaVersion"`
	Equal           bool              `json:"equal"`
	Summary         DiffSummary       `json:"summary"`
	MediaAdded      []string          `json:"mediaAdded,omitempty"`
	MediaRemoved    []string          `json:"mediaRemoved,omitempty"`
	MediaChanged    []MediaChange     `json:"mediaChanged,omitempty"`
	AliasAdded      map[string]string `json:"aliasAdded,omitempty"`
	AliasRemoved    map[string]string `json:"aliasRemoved,omitempty"`
	AliasChanged    []AliasChange     `json:"aliasChanged,omitempty"`
	UploadAdded     []string          `json:"uploadAdded,omitempty"`
	UploadRemoved   []string          `json:"uploadRemoved,omitempty"`
	UploadChanged   []UploadChange    `json:"uploadChanged,omitempty"`
	OverrideAdded   []OverrideEntry   `json:"overrideAdded,omitempty"`
	OverrideRemoved []OverrideEntry   `json:"overrideRemoved,omitempty"`
	BeforeAnomalies AnomalyReport     `json:"beforeAnomalies"`
	AfterAnomalies  AnomalyReport     `json:"afterAnomalies"`
}

// DiffSummary 比对计数摘要
type DiffSummary struct {
	BeforeMediaCount int `json:"beforeMediaCount"`
	AfterMediaCount  int `json:"afterMediaCount"`
	MediaAdded       int `json:"mediaAdded"`
	MediaRemoved     int `json:"mediaRemoved"`
	MediaChanged     int `json:"mediaChanged"`
	AliasAdded       int `json:"aliasAdded"`
	AliasRemoved     int `json:"aliasRemoved"`
	AliasChanged     int `json:"aliasChanged"`
	UploadAdded      int `json:"uploadAdded"`
	UploadRemoved    int `json:"uploadRemoved"`
	UploadChanged    int `json:"uploadChanged"`
	OverrideAdded    int `json:"overrideAdded"`
	OverrideRemoved  int `json:"overrideRemoved"`
}

// MediaChange 单条媒体资源的字段变化
type MediaChange struct {
	ID            string   `json:"id"`
	ChangedFields []string `json:"changedFields"`
	BeforeSHA256  string   `json:"beforeSha256,omitempty"`
	AfterSHA256   string   `json:"afterSha256,omitempty"`
	BeforeFormat  string   `json:"beforeFormat,omitempty"`
	AfterFormat   string   `json:"afterFormat,omitempty"`
	BeforeStatus  string   `json:"beforeStatus,omitempty"`
	AfterStatus   string   `json:"afterStatus,omitempty"`
	BeforeDisk    string   `json:"beforeDiskState,omitempty"`
	AfterDisk     string   `json:"afterDiskState,omitempty"`
}

// AliasChange 别名指向目标变化
type AliasChange struct {
	AliasID  string `json:"aliasId"`
	BeforeID string `json:"beforeTarget"`
	AfterID  string `json:"afterTarget"`
}

// UploadChange 上传录音的 owner/覆盖/访问或内容变化
type UploadChange struct {
	MediaID       string   `json:"mediaId"`
	ChangedFields []string `json:"changedFields"`
	BeforeSHA256  string   `json:"beforeSha256,omitempty"`
	AfterSHA256   string   `json:"afterSha256,omitempty"`
}

func normalizeText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func shortHash(prefix, value string) string {
	sum := sha256.Sum256([]byte(prefix + "\n" + value))
	return hex.EncodeToString(sum[:])[:16]
}

// openReadOnlyDB 以严格只读模式打开 SQLite 数据库，绝不写入或创建文件
func openReadOnlyDB(dbPath string) (*sql.DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(absPath); err != nil {
		return nil, err
	}
	u := url.URL{
		Scheme: "file",
		Path:   filepath.ToSlash(absPath),
	}
	q := u.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	u.RawQuery = q.Encode()

	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var found string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return found == name, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// resolveDataPaths 根据传入路径解析 DB 文件与 audio 目录路径
func resolveDataPaths(inputPath, explicitAudioDir string) (string, string, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return "", "", err
	}
	var dbPath, audioDir string
	if info.IsDir() {
		dbPath = filepath.Join(inputPath, "wordy.db")
		audioDir = filepath.Join(inputPath, "audio")
	} else {
		dbPath = inputPath
		audioDir = filepath.Join(filepath.Dir(inputPath), "audio")
	}
	if explicitAudioDir != "" {
		audioDir = explicitAudioDir
	}
	return dbPath, audioDir, nil
}

// CollectSnapshot 从只读副本目录（或单 DB 文件）采集音频基线快照
func CollectSnapshot(inputPath, explicitAudioDir string) (Snapshot, error) {
	dbPath, audioDir, err := resolveDataPaths(inputPath, explicitAudioDir)
	if err != nil {
		return Snapshot{}, err
	}
	db, err := openReadOnlyDB(dbPath)
	if err != nil {
		return Snapshot{}, fmt.Errorf("打开只读数据库失败: %w", err)
	}
	defer db.Close()

	snap := Snapshot{
		SchemaVersion: 1,
		Summary: SnapshotSummary{
			MediaByScope:  map[string]int{},
			MediaBySource: map[string]int{},
			MediaByFormat: map[string]int{},
			MediaByStatus: map[string]int{},
			MediaBySpeed:  map[string]int{},
		},
		Media:     map[string]MediaEntry{},
		Aliases:   map[string]string{},
		Uploads:   map[string]UploadEntry{},
		Overrides: []OverrideEntry{},
	}

	// 检查 audio 目录是否存在
	audioDirExists := false
	diskFiles := map[string]struct{}{}
	if info, statErr := os.Stat(audioDir); statErr == nil && info.IsDir() {
		audioDirExists = true
		snap.Summary.AudioDirChecked = true
		entries, readErr := os.ReadDir(audioDir)
		if readErr != nil {
			return Snapshot{}, fmt.Errorf("读取音频目录失败: %w", readErr)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(entry.Name()))
			if ext == ".wav" || ext == ".mp3" {
				diskFiles[entry.Name()] = struct{}{}
			}
		}
		snap.Summary.DiskAudioFileCount = len(diskFiles)
	}

	// 1. 读取 media 表
	hasMedia, err := tableExists(db, "media")
	if err != nil {
		return Snapshot{}, err
	}
	referencedFiles := map[string]struct{}{}
	if hasMedia {
		rows, err := db.Query("SELECT id, body FROM media ORDER BY id")
		if err != nil {
			return Snapshot{}, fmt.Errorf("读取 media 表失败: %w", err)
		}
		for rows.Next() {
			var id, body string
			if err := rows.Scan(&id, &body); err != nil {
				rows.Close()
				return Snapshot{}, err
			}
			var rec MediaRecord
			if err := json.Unmarshal([]byte(body), &rec); err != nil {
				rows.Close()
				return Snapshot{}, fmt.Errorf("解析 media[%s] JSON 失败: %w", id, err)
			}
			if rec.ID == "" {
				rec.ID = id
			}
			scope := rec.Scope
			if scope == "" {
				scope = "unknown"
			}
			source := rec.Source
			if source == "" {
				source = "unknown"
			}
			format := rec.fileFormat()
			status := rec.Status
			if status == "" {
				status = "unknown"
			}
			speed := rec.Speed
			if speed == "" {
				speed = "unknown"
			}

			expectedFile := rec.expectedFilename()
			diskState := "unchecked"
			var diskSHA string
			var diskBytes int64
			if audioDirExists {
				if rec.Status != "ready" || expectedFile == "" {
					diskState = "not_ready"
				} else {
					referencedFiles[expectedFile] = struct{}{}
					fullPath := filepath.Join(audioDir, expectedFile)
					sha, size, ferr := hashFile(fullPath)
					if errors.Is(ferr, os.ErrNotExist) {
						diskState = "missing"
						snap.Anomalies.MissingAudioFiles = append(snap.Anomalies.MissingAudioFiles, rec.ID)
					} else if ferr != nil {
						rows.Close()
						return Snapshot{}, fmt.Errorf("校验音频文件 %s 失败: %w", expectedFile, ferr)
					} else {
						diskSHA, diskBytes = sha, size
						switch {
						case rec.Bytes > 0 && size != int64(rec.Bytes):
							diskState = "size_mismatch"
							snap.Anomalies.SizeMismatchedFiles = append(snap.Anomalies.SizeMismatchedFiles, rec.ID)
						case sha != rec.SHA256:
							diskState = "hash_mismatch"
							snap.Anomalies.HashMismatchedFiles = append(snap.Anomalies.HashMismatchedFiles, rec.ID)
						default:
							diskState = "ok"
							snap.Summary.VerifiedDiskFileCount++
						}
					}
				}
			}

			entry := MediaEntry{
				ID:           rec.ID,
				Scope:        scope,
				Source:       source,
				Speed:        speed,
				Format:       format,
				Status:       status,
				TextHash:     shortHash("text", normalizeText(rec.Text)),
				SHA256:       rec.SHA256,
				Bytes:        rec.Bytes,
				ExpectedFile: expectedFile,
				DiskState:    diskState,
				DiskSHA256:   diskSHA,
				DiskBytes:    diskBytes,
			}
			snap.Media[rec.ID] = entry
			snap.Summary.MediaCount++
			snap.Summary.MediaByScope[scope]++
			snap.Summary.MediaBySource[source]++
			snap.Summary.MediaByFormat[format]++
			snap.Summary.MediaByStatus[status]++
			snap.Summary.MediaBySpeed[speed]++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		rows.Close()
	}

	// 检查孤儿音频文件（磁盘存在但 media 表未引用）
	if audioDirExists {
		for name := range diskFiles {
			if _, ok := referencedFiles[name]; !ok {
				snap.Anomalies.OrphanAudioFiles = append(snap.Anomalies.OrphanAudioFiles, name)
			}
		}
		slices.Sort(snap.Anomalies.OrphanAudioFiles)
	}

	// 2. 读取 media_aliases 表
	if ok, err := tableExists(db, "media_aliases"); err != nil {
		return Snapshot{}, err
	} else if ok {
		rows, err := db.Query("SELECT id, media_id FROM media_aliases ORDER BY id")
		if err != nil {
			return Snapshot{}, fmt.Errorf("读取 media_aliases 表失败: %w", err)
		}
		for rows.Next() {
			var aliasID, targetID string
			if err := rows.Scan(&aliasID, &targetID); err != nil {
				rows.Close()
				return Snapshot{}, err
			}
			snap.Aliases[aliasID] = targetID
			snap.Summary.AliasCount++
			if entry, exists := snap.Media[targetID]; exists {
				entry.AliasCount++
				snap.Media[targetID] = entry
			} else {
				snap.Anomalies.DanglingAliases = append(snap.Anomalies.DanglingAliases, aliasID+"->"+targetID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		rows.Close()
	}

	// 3. 读取 media_access 表
	accessByMedia := map[string]map[string]struct{}{}
	if ok, err := tableExists(db, "media_access"); err != nil {
		return Snapshot{}, err
	} else if ok {
		rows, err := db.Query("SELECT user_id, media_id FROM media_access ORDER BY media_id, user_id")
		if err != nil {
			return Snapshot{}, fmt.Errorf("读取 media_access 表失败: %w", err)
		}
		danglingAccess := map[string]struct{}{}
		for rows.Next() {
			var userID, mediaID string
			if err := rows.Scan(&userID, &mediaID); err != nil {
				rows.Close()
				return Snapshot{}, err
			}
			snap.Summary.AccessGrantCount++
			uHash := shortHash("user", userID)
			if accessByMedia[mediaID] == nil {
				accessByMedia[mediaID] = map[string]struct{}{}
			}
			accessByMedia[mediaID][uHash] = struct{}{}
			if _, exists := snap.Media[mediaID]; !exists {
				danglingAccess[mediaID] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		rows.Close()
		for mid := range danglingAccess {
			snap.Anomalies.DanglingAccessMediaIDs = append(snap.Anomalies.DanglingAccessMediaIDs, mid)
		}
		slices.Sort(snap.Anomalies.DanglingAccessMediaIDs)
	}

	// 回填每条 media 的 accessOwners（仅上传录音保留脱敏 owner 列表，共享资源记录计数）
	for mid, owners := range accessByMedia {
		entry, exists := snap.Media[mid]
		if !exists {
			continue
		}
		list := sortedKeys(owners)
		entry.AccessCount = len(list)
		if entry.Source == "upload" {
			entry.AccessOwners = list
		}
		snap.Media[mid] = entry
	}

	// 4. 读取 media_overrides 表
	overrideOwnersByMedia := map[string]map[string]struct{}{}
	if ok, err := tableExists(db, "media_overrides"); err != nil {
		return Snapshot{}, err
	} else if ok {
		rows, err := db.Query("SELECT user_id, text, speed, media_id FROM media_overrides ORDER BY user_id, text, speed")
		if err != nil {
			return Snapshot{}, fmt.Errorf("读取 media_overrides 表失败: %w", err)
		}
		for rows.Next() {
			var userID, text, speed, mediaID string
			if err := rows.Scan(&userID, &text, &speed, &mediaID); err != nil {
				rows.Close()
				return Snapshot{}, err
			}
			uHash := shortHash("user", userID)
			tHash := shortHash("text", normalizeText(text))
			ov := OverrideEntry{
				UserHash: uHash,
				TextHash: tHash,
				Speed:    speed,
				MediaID:  mediaID,
			}
			snap.Overrides = append(snap.Overrides, ov)
			snap.Summary.OverrideCount++

			if overrideOwnersByMedia[mediaID] == nil {
				overrideOwnersByMedia[mediaID] = map[string]struct{}{}
			}
			overrideOwnersByMedia[mediaID][uHash] = struct{}{}

			entry, exists := snap.Media[mediaID]
			keyDesc := uHash + ":" + speed + ":" + tHash + "->" + mediaID
			if !exists {
				snap.Anomalies.DanglingOverrides = append(snap.Anomalies.DanglingOverrides, keyDesc)
			} else if entry.Source != "upload" {
				snap.Anomalies.NonUploadOverrides = append(snap.Anomalies.NonUploadOverrides, keyDesc)
			}
			if _, hasAccess := accessByMedia[mediaID][uHash]; !hasAccess {
				snap.Anomalies.OverrideWithoutAccess = append(snap.Anomalies.OverrideWithoutAccess, keyDesc)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return Snapshot{}, err
		}
		rows.Close()
	}
	slices.SortFunc(snap.Overrides, compareOverride)

	// 5. 汇总上传录音的 owner / 覆盖 / 访问关系
	for mid, entry := range snap.Media {
		if entry.Source != "upload" {
			continue
		}
		ovOwners := sortedKeys(overrideOwnersByMedia[mid])
		acOwners := sortedKeys(accessByMedia[mid])
		snap.Uploads[mid] = UploadEntry{
			MediaID:        mid,
			Scope:          entry.Scope,
			Speed:          entry.Speed,
			Format:         entry.Format,
			Status:         entry.Status,
			TextHash:       entry.TextHash,
			SHA256:         entry.SHA256,
			DiskState:      entry.DiskState,
			OverrideOwners: ovOwners,
			AccessOwners:   acOwners,
		}
		snap.Summary.UploadCount++
		if len(ovOwners) == 0 {
			snap.Anomalies.UploadWithoutOverride = append(snap.Anomalies.UploadWithoutOverride, mid)
		}
		if len(acOwners) > 1 || len(ovOwners) > 1 {
			snap.Anomalies.MultiOwnerUploads = append(snap.Anomalies.MultiOwnerUploads, mid)
		}
	}
	slices.Sort(snap.Anomalies.MissingAudioFiles)
	slices.Sort(snap.Anomalies.SizeMismatchedFiles)
	slices.Sort(snap.Anomalies.HashMismatchedFiles)
	slices.Sort(snap.Anomalies.DanglingAliases)
	slices.Sort(snap.Anomalies.DanglingOverrides)
	slices.Sort(snap.Anomalies.NonUploadOverrides)
	slices.Sort(snap.Anomalies.OverrideWithoutAccess)
	slices.Sort(snap.Anomalies.UploadWithoutOverride)
	slices.Sort(snap.Anomalies.MultiOwnerUploads)

	// 6. 可选辅助表：media_file_gc 与 media_transcodes
	if ok, err := tableExists(db, "media_file_gc"); err == nil && ok {
		_ = db.QueryRow("SELECT count(*) FROM media_file_gc").Scan(&snap.Summary.FileGCCount)
	}
	if ok, err := tableExists(db, "media_transcodes"); err == nil && ok {
		rows, err := db.Query("SELECT state, count(*) FROM media_transcodes GROUP BY state")
		if err == nil {
			states := map[string]int{}
			for rows.Next() {
				var st string
				var cnt int
				if rows.Scan(&st, &cnt) == nil {
					states[st] = cnt
				}
			}
			rows.Close()
			if len(states) > 0 {
				snap.Summary.TranscodeByState = states
			}
		}
	}

	return snap, nil
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func compareOverride(a, b OverrideEntry) int {
	if c := strings.Compare(a.UserHash, b.UserHash); c != 0 {
		return c
	}
	if c := strings.Compare(a.Speed, b.Speed); c != 0 {
		return c
	}
	if c := strings.Compare(a.TextHash, b.TextHash); c != 0 {
		return c
	}
	return strings.Compare(a.MediaID, b.MediaID)
}

func overrideKey(o OverrideEntry) string {
	return o.UserHash + "|" + o.Speed + "|" + o.TextHash + "|" + o.MediaID
}

// CompareSnapshots 对比两份音频基线快照
func CompareSnapshots(before, after Snapshot) DiffReport {
	report := DiffReport{
		SchemaVersion: 1,
		Summary: DiffSummary{
			BeforeMediaCount: before.Summary.MediaCount,
			AfterMediaCount:  after.Summary.MediaCount,
		},
		BeforeAnomalies: before.Anomalies,
		AfterAnomalies:  after.Anomalies,
	}

	// 1. 对比 media 记录与文件哈希
	for id, b := range before.Media {
		a, exists := after.Media[id]
		if !exists {
			report.MediaRemoved = append(report.MediaRemoved, id)
			continue
		}
		var fields []string
		if b.Scope != a.Scope {
			fields = append(fields, "scope")
		}
		if b.Source != a.Source {
			fields = append(fields, "source")
		}
		if b.Speed != a.Speed {
			fields = append(fields, "speed")
		}
		if b.Format != a.Format {
			fields = append(fields, "format")
		}
		if b.Status != a.Status {
			fields = append(fields, "status")
		}
		if b.TextHash != a.TextHash {
			fields = append(fields, "textHash")
		}
		if b.SHA256 != a.SHA256 {
			fields = append(fields, "sha256")
		}
		if b.Bytes != a.Bytes {
			fields = append(fields, "bytes")
		}
		if b.DiskState != a.DiskState {
			fields = append(fields, "diskState")
		}
		if b.DiskSHA256 != a.DiskSHA256 {
			fields = append(fields, "diskSha256")
		}
		if len(fields) > 0 {
			report.MediaChanged = append(report.MediaChanged, MediaChange{
				ID:            id,
				ChangedFields: fields,
				BeforeSHA256:  b.SHA256,
				AfterSHA256:   a.SHA256,
				BeforeFormat:  b.Format,
				AfterFormat:   a.Format,
				BeforeStatus:  b.Status,
				AfterStatus:   a.Status,
				BeforeDisk:    b.DiskState,
				AfterDisk:     a.DiskState,
			})
		}
	}
	for id := range after.Media {
		if _, exists := before.Media[id]; !exists {
			report.MediaAdded = append(report.MediaAdded, id)
		}
	}
	slices.Sort(report.MediaAdded)
	slices.Sort(report.MediaRemoved)
	slices.SortFunc(report.MediaChanged, func(x, y MediaChange) int { return strings.Compare(x.ID, y.ID) })

	// 2. 对比 media_aliases
	for aliasID, bTarget := range before.Aliases {
		aTarget, exists := after.Aliases[aliasID]
		if !exists {
			if report.AliasRemoved == nil {
				report.AliasRemoved = map[string]string{}
			}
			report.AliasRemoved[aliasID] = bTarget
		} else if bTarget != aTarget {
			report.AliasChanged = append(report.AliasChanged, AliasChange{
				AliasID:  aliasID,
				BeforeID: bTarget,
				AfterID:  aTarget,
			})
		}
	}
	for aliasID, aTarget := range after.Aliases {
		if _, exists := before.Aliases[aliasID]; !exists {
			if report.AliasAdded == nil {
				report.AliasAdded = map[string]string{}
			}
			report.AliasAdded[aliasID] = aTarget
		}
	}
	slices.SortFunc(report.AliasChanged, func(x, y AliasChange) int { return strings.Compare(x.AliasID, y.AliasID) })

	// 3. 对比上传录音的 owner / 覆盖 / 访问关系
	for id, b := range before.Uploads {
		a, exists := after.Uploads[id]
		if !exists {
			report.UploadRemoved = append(report.UploadRemoved, id)
			continue
		}
		var fields []string
		if b.Scope != a.Scope {
			fields = append(fields, "scope")
		}
		if b.Format != a.Format {
			fields = append(fields, "format")
		}
		if b.Status != a.Status {
			fields = append(fields, "status")
		}
		if b.SHA256 != a.SHA256 {
			fields = append(fields, "sha256")
		}
		if b.DiskState != a.DiskState {
			fields = append(fields, "diskState")
		}
		if !slices.Equal(b.OverrideOwners, a.OverrideOwners) {
			fields = append(fields, "overrideOwners")
		}
		if !slices.Equal(b.AccessOwners, a.AccessOwners) {
			fields = append(fields, "accessOwners")
		}
		if len(fields) > 0 {
			report.UploadChanged = append(report.UploadChanged, UploadChange{
				MediaID:       id,
				ChangedFields: fields,
				BeforeSHA256:  b.SHA256,
				AfterSHA256:   a.SHA256,
			})
		}
	}
	for id := range after.Uploads {
		if _, exists := before.Uploads[id]; !exists {
			report.UploadAdded = append(report.UploadAdded, id)
		}
	}
	slices.Sort(report.UploadAdded)
	slices.Sort(report.UploadRemoved)
	slices.SortFunc(report.UploadChanged, func(x, y UploadChange) int { return strings.Compare(x.MediaID, y.MediaID) })

	// 4. 对比 media_overrides 集合
	beforeOv := map[string]OverrideEntry{}
	for _, o := range before.Overrides {
		beforeOv[overrideKey(o)] = o
	}
	afterOv := map[string]OverrideEntry{}
	for _, o := range after.Overrides {
		afterOv[overrideKey(o)] = o
	}
	for k, o := range beforeOv {
		if _, ok := afterOv[k]; !ok {
			report.OverrideRemoved = append(report.OverrideRemoved, o)
		}
	}
	for k, o := range afterOv {
		if _, ok := beforeOv[k]; !ok {
			report.OverrideAdded = append(report.OverrideAdded, o)
		}
	}
	slices.SortFunc(report.OverrideAdded, compareOverride)
	slices.SortFunc(report.OverrideRemoved, compareOverride)

	report.Summary.MediaAdded = len(report.MediaAdded)
	report.Summary.MediaRemoved = len(report.MediaRemoved)
	report.Summary.MediaChanged = len(report.MediaChanged)
	report.Summary.AliasAdded = len(report.AliasAdded)
	report.Summary.AliasRemoved = len(report.AliasRemoved)
	report.Summary.AliasChanged = len(report.AliasChanged)
	report.Summary.UploadAdded = len(report.UploadAdded)
	report.Summary.UploadRemoved = len(report.UploadRemoved)
	report.Summary.UploadChanged = len(report.UploadChanged)
	report.Summary.OverrideAdded = len(report.OverrideAdded)
	report.Summary.OverrideRemoved = len(report.OverrideRemoved)

	report.Equal = report.Summary.MediaAdded == 0 &&
		report.Summary.MediaRemoved == 0 &&
		report.Summary.MediaChanged == 0 &&
		report.Summary.AliasAdded == 0 &&
		report.Summary.AliasRemoved == 0 &&
		report.Summary.AliasChanged == 0 &&
		report.Summary.UploadAdded == 0 &&
		report.Summary.UploadRemoved == 0 &&
		report.Summary.UploadChanged == 0 &&
		report.Summary.OverrideAdded == 0 &&
		report.Summary.OverrideRemoved == 0

	return report
}

func loadSnapshotOrCollect(path, audioDir string) (Snapshot, error) {
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return Snapshot{}, err
		}
		var snap Snapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return Snapshot{}, fmt.Errorf("解析快照 JSON 失败: %w", err)
		}
		return snap, nil
	}
	return CollectSnapshot(path, audioDir)
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "snapshot":
		fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dataPath := fs.String("data", "", "只读数据目录（包含 wordy.db 与可选 audio/）或单个 SQLite 文件路径")
		audioDir := fs.String("audio-dir", "", "可选：显式指定 audio 目录路径")
		outPath := fs.String("out", "", "可选：将脱敏 JSON 快照写入文件，默认输出到 stdout")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *dataPath == "" {
			fmt.Fprintln(stderr, "错误: 必须指定 --data")
			return 2
		}
		snap, err := CollectSnapshot(*dataPath, *audioDir)
		if err != nil {
			fmt.Fprintf(stderr, "采集快照失败: %v\n", err)
			return 1
		}
		encoded, err := json.MarshalIndent(snap, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "序列化快照失败: %v\n", err)
			return 1
		}
		encoded = append(encoded, '\n')
		if *outPath != "" {
			if err := os.WriteFile(*outPath, encoded, 0600); err != nil {
				fmt.Fprintf(stderr, "写入输出文件失败: %v\n", err)
				return 1
			}
			return 0
		}
		_, _ = stdout.Write(encoded)
		return 0

	case "compare":
		fs := flag.NewFlagSet("compare", flag.ContinueOnError)
		fs.SetOutput(stderr)
		beforePath := fs.String("before", "", "基线只读数据目录、SQLite 文件或快照 .json 文件")
		afterPath := fs.String("after", "", "待比对只读数据目录、SQLite 文件或快照 .json 文件")
		beforeAudio := fs.String("before-audio-dir", "", "可选：显式指定 before 的 audio 目录")
		afterAudio := fs.String("after-audio-dir", "", "可选：显式指定 after 的 audio 目录")
		failOnDiff := fs.Bool("fail-on-diff", false, "存在差异时返回退出码 1")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *beforePath == "" || *afterPath == "" {
			fmt.Fprintln(stderr, "错误: 必须同时指定 --before 与 --after")
			return 2
		}
		beforeSnap, err := loadSnapshotOrCollect(*beforePath, *beforeAudio)
		if err != nil {
			fmt.Fprintf(stderr, "读取 before 失败: %v\n", err)
			return 1
		}
		afterSnap, err := loadSnapshotOrCollect(*afterPath, *afterAudio)
		if err != nil {
			fmt.Fprintf(stderr, "读取 after 失败: %v\n", err)
			return 1
		}
		diff := CompareSnapshots(beforeSnap, afterSnap)
		encoded, err := json.MarshalIndent(diff, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "序列化比对报告失败: %v\n", err)
			return 1
		}
		encoded = append(encoded, '\n')
		_, _ = stdout.Write(encoded)
		if *failOnDiff && !diff.Equal {
			return 1
		}
		return 0

	default:
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "用法:")
	fmt.Fprintln(w, "  audio-baseline snapshot --data <只读副本目录|db文件> [--audio-dir <目录>] [--out <文件.json>]")
	fmt.Fprintln(w, "  audio-baseline compare --before <目录|db|snapshot.json> --after <目录|db|snapshot.json> [--fail-on-diff]")
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}
