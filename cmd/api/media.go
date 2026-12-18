package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const audioVersion = "kokoro-1.0-af_heart-en-us-normalize1"

type Media struct {
	Scope      string `json:"scope,omitempty"`
	ID         string `json:"id"`
	Text       string `json:"text"`
	Speed      string `json:"speed"`
	Voice      string `json:"voice"`
	Source     string `json:"source"`
	Format     string `json:"format,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	URL        string `json:"url,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
	RetryAfter int64  `json:"retryAfter,omitempty"`
}

const mediaAccountLimit = 8

// 后台预热独立预算（不消耗交互 8 次）：每 owner 每分钟 2 次、最多 1 个 outstanding。
// 管理员批量任务使用后台优先级但保留其自身 8/min 与 outstanding 上限（见 mediaBudgetLimits）。
const (
	mediaBackgroundAccountLimit     = 2
	mediaBackgroundOutstandingLimit = 1
)

var errMediaCapacity = errors.New("准备任务较多，请稍后重试")

type mediaBudget struct {
	until time.Time
	count int
}

type mediaService struct {
	interactiveBudgets map[string]mediaBudget
	backgroundBudgets  map[string]mediaBudget
	pendingJobs        map[string]mediaJob
	store              *store
	directory          string
	engineURL          string
	queue              *priorityMediaQueue
	mu                 sync.Mutex
	batchMu            sync.Mutex
	client             *http.Client
	provider           string
	encode             mp3Encoder
	encodeFileFn       mp3FileEncoder
	mp3ByDefault       bool
	prepareInterval    time.Duration
}

// encoderAvailable 表示存在任一可用编码器（生产文件版优先，旧 encode 内存版为兼容回退）。
func (service *mediaService) encoderAvailable() bool {
	return service.encode != nil || service.encodeFileFn != nil
}

const audioFormatSettingKey = "audio_format"

// audioFormatSetting 读取管理员在后台显式配置的生成格式（"mp3"/"wav"），未配置返回 ""。
func (service *mediaService) audioFormatSetting() string {
	var value string
	if err := service.store.QueryRow("SELECT value FROM app_settings WHERE key=?", audioFormatSettingKey).Scan(&value); err != nil {
		return ""
	}
	if value == "mp3" || value == "wav" {
		return value
	}
	return ""
}

// mp3GenerationEnabled 表示当前是否把新生成的共享音频转码为 MP3：
// 管理员设置优先，未设置时跟随启动缺省（环境变量 WORDY_AUDIO_FORMAT，缺省 mp3）；
// 无可用 ffmpeg 编码器时恒为 false（回退 WAV，Windows 无 ffmpeg 开箱即用）。
func (service *mediaService) mp3GenerationEnabled() bool {
	if !service.encoderAvailable() {
		return false
	}
	switch service.audioFormatSetting() {
	case "wav":
		return false
	case "mp3":
		return true
	}
	return service.mp3ByDefault
}

type audioSettingsResponse struct {
	Configured       string `json:"configured"`       // 管理员显式配置："mp3"/"wav"，"" 表示跟随缺省
	Format           string `json:"format"`           // 当前有效配置（未配置时已解析环境缺省）："mp3"/"wav"
	EffectiveMP3     bool   `json:"effectiveMp3"`     // 本次运行是否实际转码（有效配置为 mp3 且编码器可用）
	EncoderAvailable bool   `json:"encoderAvailable"` // 启动探测是否找到 ffmpeg 编码器
}

func (service *mediaService) audioSettingsSnapshot() audioSettingsResponse {
	configured := service.audioFormatSetting()
	format := configured
	if format == "" {
		if service.mp3ByDefault {
			format = "mp3"
		} else {
			format = "wav"
		}
	}
	return audioSettingsResponse{
		Configured:       configured,
		Format:           format,
		EffectiveMP3:     service.mp3GenerationEnabled(),
		EncoderAvailable: service.encoderAvailable(),
	}
}

// adminSettingsRoutes 注册管理员音频格式设置接口；鉴权由 adminMux 的 requireAdmin 统一包装。
func (service *mediaService) adminSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/settings/audio", func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(writer, 200, service.audioSettingsSnapshot())
	})
	mux.HandleFunc("POST /api/admin/settings/audio", func(writer http.ResponseWriter, request *http.Request) {
		var input struct {
			Format string `json:"format"`
		}
		if err := json.NewDecoder(io.LimitReader(request.Body, 1<<10)).Decode(&input); err != nil || (input.Format != "mp3" && input.Format != "wav") {
			http.Error(writer, "音频格式仅支持 mp3 或 wav", 400)
			return
		}
		if _, err := service.store.Exec("INSERT INTO app_settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", audioFormatSettingKey, input.Format); err != nil {
			http.Error(writer, "无法保存音频设置", 500)
			return
		}
		writeJSON(writer, 200, service.audioSettingsSnapshot())
	})
}

func mediaID(text, speed string) string {
	digest := sha256.Sum256([]byte(audioVersion + "\n" + speed + "\n" + strings.Join(strings.Fields(text), " ")))
	return hex.EncodeToString(digest[:])
}
func validMediaRequest(text, speed string) bool {
	return len([]rune(strings.TrimSpace(text))) > 0 && len([]rune(text)) <= 300 && (speed == "normal" || speed == "slow")
}

// 方案 A：服务端只生成正常速音频。旧客户端的 slow 请求在校验之后统一归一为
// normal 再走既有解析/入队/上传/批量逻辑（id 与 override 键随之恒为 normal，
// 正常速条目的哈希不变）；存量 slow 记录与文件不删除、不改写。
// 校验仍接受 slow 以兼容旧客户端，返回正常条目。引擎 payload 恒 1.0，
// 慢速 0.8 由前端播放器 playbackRate 实现。
func normalizedMediaSpeed(speed string) string {
	if speed == "slow" {
		return "normal"
	}
	return speed
}
func newMediaService(database *store, directory, engineURL string, providers ...string) *mediaService {
	service := &mediaService{interactiveBudgets: make(map[string]mediaBudget), backgroundBudgets: make(map[string]mediaBudget), pendingJobs: make(map[string]mediaJob), store: database, directory: directory, engineURL: engineURL, queue: newPriorityMediaQueue(), client: &http.Client{Timeout: 120 * time.Second}, mp3ByDefault: true}
	service.provider = "python"
	if strings.Contains(engineURL, ":8861") {
		service.provider = "go"
	}
	if len(providers) > 0 {
		service.provider = providers[0]
	}
	records, _ := database.list("media")
	for _, record := range records {
		var media Media
		if json.Unmarshal(record, &media) != nil {
			continue
		}
		if media.Status == "queued" || media.Status == "generating" {
			// worker-down 中断与永久失败区分：interrupted + RetryAfter=0（可立即重试恢复），
			// 而生成失败为 failed + RetryAfter 15 分钟冷却。
			media.Status = "interrupted"
			media.Error = "上次准备被中断，请重试"
			media.RetryAfter = 0
			if err := database.put("media", media.ID, media); err != nil {
				log.Printf("Mark interrupted audio %s as interrupted: %v", media.ID, err)
			}
		}
	}
	if err := service.migrateSharedAudio(); err != nil {
		log.Printf("Audio sharing migration deferred; existing recordings preserved: %v", err)
	}
	return service
}
func (service *mediaService) resolve(text, speed string, retry bool, owners ...string) (Media, error) {
	owner := ""
	if len(owners) > 0 {
		owner = owners[0]
	}
	return service.resolveWithPriority(text, speed, retry, owner, mediaInteractive)
}

// resolveWithPriority 与 resolve 相同的 override 优先语义，额外携带显式优先级。
// 后台（预热/管理员批量）走此入口且必须带真实 owner，禁止空 owner 绕过限流。
func (service *mediaService) resolveWithPriority(text, speed string, retry bool, owner string, priority mediaPriority) (Media, error) {
	speed = normalizedMediaSpeed(speed)
	if priority == mediaBackground && owner == "" {
		return Media{}, errMediaCapacity
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	if owner != "" {
		if uploaded, found, err := service.override(owner, text, speed); err != nil || found {
			return uploaded, err
		}
	}
	return service.resolveWithPriorityLocked(text, speed, retry, owner, priority)
}

// resolveSharedLocked 保留为交互优先级包装（调用方须持有 service.mu）。
func (service *mediaService) resolveSharedLocked(text, speed string, retry bool, owner string) (Media, error) {
	return service.resolveWithPriorityLocked(text, speed, retry, owner, mediaInteractive)
}

// mediaBudgetLimits 返回（每分钟次数、outstanding 上限）。管理员批量保留自身 8/min。
func mediaBudgetLimits(owner string, priority mediaPriority) (int, int) {
	if priority == mediaBackground {
		if owner == batchMediaOwner {
			return mediaAccountLimit, mediaAccountLimit
		}
		return mediaBackgroundAccountLimit, mediaBackgroundOutstandingLimit
	}
	return mediaAccountLimit, mediaAccountLimit
}

func (service *mediaService) sweepBudgets(now time.Time) {
	for account, budget := range service.interactiveBudgets {
		if !budget.until.After(now) {
			delete(service.interactiveBudgets, account)
		}
	}
	for account, budget := range service.backgroundBudgets {
		if !budget.until.After(now) {
			delete(service.backgroundBudgets, account)
		}
	}
}

func (service *mediaService) budgetsFor(priority mediaPriority) map[string]mediaBudget {
	if priority == mediaBackground {
		return service.backgroundBudgets
	}
	return service.interactiveBudgets
}

func (service *mediaService) outstandingFor(owner string, priority mediaPriority) int {
	n := 0
	for _, job := range service.pendingJobs {
		if job.owner == owner && job.priority == priority {
			n++
		}
	}
	return n
}

func (service *mediaService) backgroundOutstandingLocked() int {
	n := 0
	for _, job := range service.pendingJobs {
		if job.priority == mediaBackground {
			n++
		}
	}
	return n
}

// tryPromoteLocked 尝试将已排队的后台任务提升为交互（须持有 mu）。
// 交互预算不足或交互队列满时保留后台任务（不报错拒绝）；
// 已进入 generating（已离开队列）的任务不可抢占，直接返回。
func (service *mediaService) tryPromoteLocked(id, owner string) {
	pending, ok := service.pendingJobs[id]
	if !ok || pending.priority != mediaBackground {
		return
	}
	now := time.Now()
	service.sweepBudgets(now)
	budget := service.interactiveBudgets[owner]
	if budget.count >= mediaAccountLimit || service.outstandingFor(owner, mediaInteractive) >= mediaAccountLimit {
		return
	}
	if service.queue.interactiveLen() >= mediaInteractiveQueueCapacity {
		return
	}
	if !service.queue.promote(id) {
		return
	}
	if budget.count == 0 {
		budget.until = now.Add(time.Minute)
	}
	budget.count++
	service.interactiveBudgets[owner] = budget
	pending.priority = mediaInteractive
	pending.owner = owner
	service.pendingJobs[id] = pending
}

func (service *mediaService) resolveWithPriorityLocked(text, speed string, retry bool, owner string, priority mediaPriority) (Media, error) {
	speed = normalizedMediaSpeed(speed)
	if priority == mediaBackground && owner == "" {
		return Media{}, errMediaCapacity
	}
	id := service.id(text, speed)
	var existing Media
	err := service.store.get("media", id, &existing)
	if err == nil {
		if existing.Status == "ready" {
			if _, err := os.Stat(service.filename(existing)); err == nil {
				return existing, nil
			}
			existing.Status = "failed"
			existing.Error = "本机音频文件缺失"
			if err := service.store.put("media", id, existing); err != nil {
				log.Printf("Mark audio %s as failed (file missing): %v", id, err)
			}
		}
		if existing.Status == "queued" || existing.Status == "generating" {
			// 同 mediaID 只生成一次：命中在册任务直接返回；交互请求后台任务时尝试提升。
			if priority == mediaInteractive && existing.Status == "queued" {
				service.tryPromoteLocked(id, owner)
			}
			return existing, nil
		}
		if existing.Status != "failed" && existing.Status != "interrupted" {
			return existing, nil
		}
		if !retry || existing.RetryAfter > time.Now().Unix() {
			return existing, nil
		}
		// failed（冷却已过）/ interrupted（RetryAfter=0 立即可恢复）继续创建新任务。
	} else if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	now := time.Now()
	service.sweepBudgets(now)
	budgets := service.budgetsFor(priority)
	budget := budgets[owner]
	limit, outstandingLimit := mediaBudgetLimits(owner, priority)
	queueFull := service.queue.interactiveLen() >= mediaInteractiveQueueCapacity
	if priority == mediaBackground {
		queueFull = service.queue.backgroundLen() >= mediaBackgroundQueueCapacity
	}
	if queueFull || service.outstandingFor(owner, priority) >= outstandingLimit || budget.count >= limit {
		return Media{}, errMediaCapacity
	}
	media := Media{ID: id, Scope: "shared", Text: strings.Join(strings.Fields(text), " "), Speed: speed, Voice: "Heart · 美式英语", Source: "kokoro-" + service.provider, Status: "queued"}
	// 先落库 queued，成功后才扣预算与入队（同一 mutex 下 enqueue 必成功）；落库失败不入队。
	if err := service.store.put("media", id, media); err != nil {
		return media, err
	}
	if budget.count == 0 {
		budget.until = now.Add(time.Minute)
	}
	budget.count++
	budgets[owner] = budget
	job := mediaJob{id: id, owner: owner, priority: priority}
	service.pendingJobs[id] = job
	if !service.queue.enqueue(job) {
		delete(service.pendingJobs, id)
		return Media{}, errMediaCapacity
	}
	return media, nil
}
func (service *mediaService) filename(media Media) string {
	return filepath.Join(service.directory, "audio", media.ID+"-"+media.SHA256+"."+media.fileFormat())
}
func (service *mediaService) id(text, speed string) string {
	return sharedMediaID(text, normalizedMediaSpeed(speed), service.provider)
}
func validWAV(data []byte) bool {
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" || int(binary.LittleEndian.Uint32(data[4:8]))+8 != len(data) {
		return false
	}
	formatOK, dataOK := false, false
	for offset := 12; offset+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		start := offset + 8
		if size < 0 || size > len(data)-start {
			return false
		}
		switch string(data[offset : offset+4]) {
		case "fmt ":
			if size >= 16 {
				format := data[start : start+size]
				channels := binary.LittleEndian.Uint16(format[2:4])
				formatOK = binary.LittleEndian.Uint16(format[:2]) == 1 && (channels == 1 || channels == 2) && binary.LittleEndian.Uint32(format[4:8]) >= 8000 && binary.LittleEndian.Uint16(format[14:16]) == 16
			}
		case "data":
			dataOK = size > 0 && size%2 == 0
		}
		offset = start + size + size%2
	}
	return formatOK && dataOK
}
func (service *mediaService) saveAudio(media Media, data []byte) (Media, error) {
	recording, err := service.writeRecording(media, data)
	if err != nil {
		return recording, err
	}
	if !service.mp3GenerationEnabled() || recording.Scope != "shared" || recording.fileFormat() != "wav" {
		return recording, service.store.put("media", recording.ID, recording)
	}
	if err := service.queueTranscode(recording); err != nil {
		log.Printf("Schedule MP3 for %s: %v", recording.ID, err)
		return recording, service.store.put("media", recording.ID, recording)
	}
	return recording, nil
}
func (service *mediaService) writeRecording(media Media, data []byte) (Media, error) {
	media.Format = media.fileFormat()
	if !validRecording(media.Format, data) {
		return media, errInvalidRecording
	}
	digest := sha256.Sum256(data)
	media.SHA256 = hex.EncodeToString(digest[:])
	media.Bytes = len(data)
	media.Status = "ready"
	media.Error = ""
	media.RetryAfter = 0
	media.URL = "/api/media/" + media.ID + "/file?rev=" + media.SHA256
	filename := service.filename(media)
	if err := os.WriteFile(filename+".part", data, 0600); err != nil {
		return media, err
	}
	if err := os.Rename(filename+".part", filename); err != nil {
		_ = os.Remove(filename + ".part")
		return media, err
	}
	return media, nil
}
func (service *mediaService) run(ctx context.Context) {
	var ticks <-chan time.Time
	var preparation preparationScan
	if service.prepareInterval > 0 {
		ticker := time.NewTicker(service.prepareInterval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if err := service.prepareNext(ctx, &preparation); err != nil && ctx.Err() == nil {
				log.Printf("Scheduled audio preparation: %v", err)
			}
		case <-service.queue.wake:
			// 单个 worker 顺序消费：pop 严格交互优先，不得并发推理（引擎原生锁之外不再加并发）。
			service.mu.Lock()
			job, ok := service.queue.pop()
			if !ok {
				service.mu.Unlock()
				continue
			}
			id := job.id
			var media Media
			err := service.store.get("media", id, &media)
			if err != nil || media.Status != "queued" {
				delete(service.pendingJobs, id)
				service.mu.Unlock()
				continue
			}
			media.Status = "generating"
			err = service.store.put("media", id, media)
			if err != nil {
				delete(service.pendingJobs, id)
			}
			service.mu.Unlock()
			if err != nil {
				log.Printf("Mark audio %s as generating: %v", id, err)
				continue
			}
			// 方案 A：新任务的 Speed 恒为 normal（resolve 已归一），引擎恒以 1.0 合成；
			// 慢速 0.8 改由播放器调速。存量 slow 记录若仍在队列亦按 1.0 合成，不再产生慢速音频。
			payload, _ := json.Marshal(map[string]any{"text": media.Text, "speed": 1.0})
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, service.engineURL+"/synthesize", bytes.NewReader(payload))
			var data []byte
			if err == nil {
				request.Header.Set("Content-Type", "application/json")
				var response *http.Response
				response, err = service.client.Do(request)
				if err == nil {
					if response.StatusCode != http.StatusOK {
						err = fmt.Errorf("语音引擎返回 %d", response.StatusCode)
					} else {
						data, err = io.ReadAll(io.LimitReader(response.Body, audioFileLimit+1))
					}
					response.Body.Close()
				}
			}
			service.mu.Lock()
			if err == nil {
				_, err = service.saveAudio(media, data)
			}
			if err != nil {
				media.Status = "failed"
				media.Error = "生成失败：请确认本地语音引擎已就绪后重试"
				media.RetryAfter = time.Now().Add(15 * time.Minute).Unix()
				if putErr := service.store.put("media", id, media); putErr != nil {
					log.Printf("Mark audio %s as failed: %v", id, putErr)
				}
			}
			delete(service.pendingJobs, id)
			service.mu.Unlock()
		}
	}
}
func (service *mediaService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/engine", func(writer http.ResponseWriter, request *http.Request) {
		ready := service.engineReady(request.Context())
		message := "语音引擎暂未就绪，请稍后重试。已下载的录音仍可播放。"
		if ready {
			message = "本地语音引擎已就绪"
		}
		writeJSON(writer, 200, map[string]any{"ready": ready, "provider": service.provider, "voice": "Heart · 美式英语", "model": "Kokoro 1.0", "message": message,
			"mp3Enabled": service.mp3GenerationEnabled(), "automaticPreparation": service.prepareInterval > 0})
	})
	mux.HandleFunc("GET /api/media", func(writer http.ResponseWriter, request *http.Request) {
		var items []json.RawMessage
		var err error
		if u := currentUser(request); u != nil {
			items = []json.RawMessage{}
			rows, e := service.store.Query("SELECT m.body FROM media m JOIN media_access a ON a.media_id=m.id WHERE a.user_id=? ORDER BY m.rowid", u.ID)
			err = e
			if e == nil {
				for rows.Next() {
					var body string
					if err = rows.Scan(&body); err != nil {
						break
					}
					items = append(items, json.RawMessage(body))
				}
				if err == nil {
					err = rows.Err()
				}
				rows.Close()
			}
		} else {
			// 无登录用户时 fail-closed：返回空列表，不再返回全部媒体。
			items = []json.RawMessage{}
		}
		if err != nil {
			http.Error(writer, "读取失败", 500)
			return
		}
		writeJSON(writer, 200, service.effectiveMedia(items))
	})
	mux.HandleFunc("POST /api/media/upload", func(writer http.ResponseWriter, request *http.Request) {
		text, speed := request.URL.Query().Get("text"), request.URL.Query().Get("speed")
		if !validMediaRequest(text, speed) {
			http.Error(writer, "文本或语速无效", 400)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, audioFileLimit))
		if err != nil {
			http.Error(writer, "请上传不超过 10 MB 的音频文件", 400)
			return
		}
		service.mu.Lock()
		defer service.mu.Unlock()
		owner := ""
		if u := currentUser(request); u != nil {
			owner = u.ID
		}
		media, err := service.saveUpload(owner, text, speed, data)
		if errors.Is(err, errInvalidRecording) {
			http.Error(writer, "请上传有效的 MP3 或 PCM 16 位 WAV 文件（最大 10 MB）", 400)
			return
		}
		if err != nil {
			http.Error(writer, "保存录音失败", 500)
			return
		}
		if err := service.grant(request, media.ID); err != nil {
			http.Error(writer, "保存访问权限失败", 500)
			return
		}
		writeJSON(writer, 200, media)
	})
	service.previewRoutes(mux, "/api/media")
}

func (service *mediaService) previewRoutes(mux *http.ServeMux, path string) {
	writeMedia := func(writer http.ResponseWriter, media Media) {
		if suffix, ok := strings.CutPrefix(media.URL, "/api/media/"); ok {
			media.URL = path + "/" + suffix
		}
		writeJSON(writer, 200, media)
	}
	mux.HandleFunc("POST "+path+"/available", func(writer http.ResponseWriter, request *http.Request) {
		var input struct {
			Text  string `json:"text"`
			Speed string `json:"speed"`
		}
		if readJSON(writer, request, &input) != nil || !validMediaRequest(input.Text, input.Speed) {
			http.Error(writer, "文本或语速无效", 400)
			return
		}
		input.Speed = normalizedMediaSpeed(input.Speed)
		service.mu.Lock()
		defer service.mu.Unlock()
		owner := mediaOwner(request)
		media, found, err := service.override(owner, input.Text, input.Speed)
		if err == nil && !found {
			err = service.store.get("media", service.id(input.Text, input.Speed), &media)
		}
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(writer, 200, nil)
			return
		}
		if err != nil {
			http.Error(writer, "读取音频失败", 500)
			return
		}
		if media.Status != "ready" {
			writeJSON(writer, 200, nil)
			return
		}
		if _, err := os.Stat(service.filename(media)); err != nil {
			writeJSON(writer, 200, nil)
			return
		}
		if err := service.grant(request, media.ID); err != nil {
			http.Error(writer, "保存访问权限失败", 500)
			return
		}
		writeMedia(writer, media)
	})
	// 只读状态查询：不创建 TTS 任务、不授予新访问、不写任何记录（仅授权读取）。
	// 权限：须登录（owner 非空 fail-closed）；个人录音走当前 owner 的 override 判定；
	// 共享录音须已有 media_access grant 才返回 ready+URL，无授权一律 missing（不泄露资源）。
	mux.HandleFunc("GET "+path+"/status", func(writer http.ResponseWriter, request *http.Request) {
		text, speed := request.URL.Query().Get("text"), normalizedMediaSpeed(request.URL.Query().Get("speed"))
		if !validMediaRequest(text, speed) {
			http.Error(writer, "文本或语速无效", 400)
			return
		}
		owner := mediaOwner(request)
		if owner == "" {
			http.NotFound(writer, request)
			return
		}
		writeReady := func(media Media) {
			if suffix, ok := strings.CutPrefix(media.URL, "/api/media/"); ok {
				media.URL = path + "/" + suffix
			}
			writeJSON(writer, 200, map[string]any{"status": "ready", "media": media})
		}
		writeMissing := func() { writeJSON(writer, 200, map[string]any{"status": "missing"}) }
		if media, found, err := service.override(owner, text, speed); err != nil {
			http.Error(writer, "读取音频失败", 500)
			return
		} else if found {
			if media.Status == "ready" {
				if _, err := os.Stat(service.filename(media)); err == nil {
					writeReady(media)
					return
				}
			}
			writeMissing()
			return
		}
		id := service.id(text, speed)
		var granted int
		if err := service.store.QueryRow("SELECT 1 FROM media_access WHERE user_id=? AND media_id=?", owner, id).Scan(&granted); err != nil {
			writeMissing()
			return
		}
		var media Media
		if err := service.store.get("media", id, &media); err != nil || media.Status != "ready" {
			writeMissing()
			return
		}
		if _, err := os.Stat(service.filename(media)); err != nil {
			writeMissing()
			return
		}
		writeReady(media)
	})
	mux.HandleFunc("POST "+path+"/resolve", func(writer http.ResponseWriter, request *http.Request) {
		var input struct {
			Text  string `json:"text"`
			Speed string `json:"speed"`
			Retry bool   `json:"retry"`
		}
		if readJSON(writer, request, &input) != nil || !validMediaRequest(input.Text, input.Speed) {
			http.Error(writer, "英文不超过 300 字符；速度须为 normal 或 slow", 400)
			return
		}
		media, err := service.resolve(input.Text, input.Speed, input.Retry, mediaOwner(request))
		if errors.Is(err, errMediaCapacity) {
			writer.Header().Set("Retry-After", "60")
			http.Error(writer, err.Error(), http.StatusTooManyRequests)
			return
		}
		if err != nil {
			http.Error(writer, "保存音频任务失败", 500)
			return
		}
		if err := service.grant(request, media.ID); err != nil {
			http.Error(writer, "保存访问权限失败", 500)
			return
		}
		writeMedia(writer, media)
	})
	mux.HandleFunc("GET "+path+"/{id}", func(writer http.ResponseWriter, request *http.Request) {
		id := service.canonicalID(request.PathValue("id"))
		if !service.access(request, id) {
			http.NotFound(writer, request)
			return
		}
		var media Media
		if service.store.get("media", id, &media) != nil {
			http.Error(writer, "音频未准备", 404)
			return
		}
		if media.Status == "ready" {
			if _, err := os.Stat(service.filename(media)); err != nil {
				media.Status = "failed"
				media.Error = "本机音频文件缺失，请重试"
			}
		}
		writeMedia(writer, media)
	})
	mux.HandleFunc("GET "+path+"/{id}/file", func(writer http.ResponseWriter, request *http.Request) {
		id := service.canonicalID(request.PathValue("id"))
		if !service.access(request, id) {
			http.NotFound(writer, request)
			return
		}
		var media Media
		if service.store.get("media", id, &media) != nil || media.Status != "ready" {
			http.Error(writer, "音频未准备", 404)
			return
		}
		if revision := request.URL.Query().Get("rev"); revision != "" && revision != media.SHA256 {
			if !service.retainsWAV(id, revision, time.Now()) {
				http.Error(writer, "音频版本已更新", 409)
				return
			}
			media.SHA256, media.Format = revision, "wav"
		}
		writer.Header().Set("Content-Type", media.contentType())
		writer.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		if mediaOwner(request) != "" {
			writer.Header().Set("Cache-Control", "private, no-store")
		}
		http.ServeFile(writer, request, service.filename(media))
	})
}

func mediaOwner(r *http.Request) string {
	if currentAdmin(r) != nil {
		return "@public"
	}
	if u := currentUser(r); u != nil {
		return u.ID
	}
	return ""
}

func (s *mediaService) grant(r *http.Request, id string) error {
	if owner := mediaOwner(r); owner != "" {
		return s.grantUser(owner, id)
	}
	return nil
}
func (s *mediaService) grantUser(owner, id string) error {
	_, err := s.store.Exec("INSERT OR IGNORE INTO media_access(user_id,media_id) VALUES(?,?)", owner, id)
	return err
}
func (s *mediaService) access(r *http.Request, id string) bool {
	owner := mediaOwner(r)
	if owner == "" {
		// 无 owner（未登录且非平台管理员）一律拒绝，不再默认放行。
		return false
	}
	var found int
	return s.store.QueryRow("SELECT 1 FROM media_access WHERE user_id=? AND media_id=?", owner, id).Scan(&found) == nil
}
