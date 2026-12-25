package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var releaseVersion = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("LexiKite", releaseVersion)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "init-admin" {
		os.Exit(runInitAdminCLI(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if err := runServer(); err != nil {
		log.Printf("Wordy API stopped: %v", err)
		os.Exit(1)
	}
}

// runServer 返回 error 而非在资源打开后 log.Fatal，确保 defer 能按序关闭
// 字典与数据库。排空失败且仍有在途 handler 时置 skipClose，交由 OS 退出收尾。
func runServer() error {
	directory := os.Getenv("WORDY_DATA_DIR")
	if directory == "" {
		directory = "data"
	}
	if err := os.MkdirAll(filepath.Join(directory, "audio"), 0700); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return err
	}
	database, err := openStore(filepath.Join(directory, "wordy.db"))
	if err != nil {
		return err
	}
	var dict *dictionary
	skipClose := false
	defer func() {
		if skipClose {
			return
		}
		if dict != nil {
			_ = dict.Close()
		}
		_ = database.Close()
	}()
	signalCtx, stopSignals := signal.NotifyContext(context.Background(), terminationSignals()...)
	defer stopSignals()
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	ttsCtx, stopTTS := context.WithCancel(context.Background())
	defer stopTTS()
	configuredEngineURL := os.Getenv("WORDY_TTS_URL")
	engineURL := configuredEngineURL
	provider := os.Getenv("WORDY_TTS_PROVIDER")
	if provider == "" {
		provider = "go"
	}
	if provider != "go" && provider != "python" {
		return errors.New("WORDY_TTS_PROVIDER must be go or python")
	}
	var ttsWorkers sync.WaitGroup
	ttsStarted := false
	if shouldLaunchLocalTTS(configuredEngineURL) {
		engineURL = "http://127.0.0.1:8861"
		binary := os.Getenv("WORDY_TTS_BINARY")
		if binary == "" {
			binary = "bin/wordy-tts"
		}
		args := []string{"--models", filepath.Join(directory, "models", "kokoro-multi-lang-v1_0")}
		if provider == "python" {
			engineURL = "http://127.0.0.1:8860"
			binary = ".venv-tts/bin/python"
			args = []string{"scripts/tts_worker.py", "--models", filepath.Join(directory, "models")}
		}
		ttsStarted = startLocalTTS(ttsCtx, configuredEngineURL, binary, args, nil, &ttsWorkers)
	}
	media := newMediaService(database, directory, engineURL, provider)
	media.prepareInterval = defaultPrepareInterval
	if configured := os.Getenv("WORDY_AUDIO_PREPARE_INTERVAL"); configured != "" {
		interval, err := time.ParseDuration(configured)
		if err != nil || (interval != 0 && interval < time.Second) {
			return errors.New("WORDY_AUDIO_PREPARE_INTERVAL must be 0 or a duration of at least 1s")
		}
		media.prepareInterval = interval
	}
	// WORDY_AUDIO_FORMAT 现在只是管理员未在后台显式配置（app_settings.audio_format）时的缺省：
	// 缺省 mp3（省流量），env=wav 则缺省不转。编码器始终探测（供后台随时开启而无需重启），
	// 无编码器时自动回退 WAV，Windows 等无 ffmpeg 环境开箱即用。
	switch configuredAudioFormat := os.Getenv("WORDY_AUDIO_FORMAT"); configuredAudioFormat {
	case "", "mp3", "wav":
		media.mp3ByDefault = configuredAudioFormat != "wav"
		binary := os.Getenv("WORDY_FFMPEG_BINARY")
		if binary == "" {
			binary = "ffmpeg"
		}
		probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
		media.encode, err = findMP3Encoder(probeCtx, binary)
		if err == nil {
			// 文件版编码器优先供转码使用；旧内存版保留兼容（门控/回退）。
			if fileEncoder, ferr := findMP3FileEncoder(probeCtx, binary); ferr == nil {
				media.encodeFileFn = fileEncoder
			} else {
				log.Printf("MP3 file encoder unavailable, falling back to in-memory encoder: %v", ferr)
			}
		}
		cancelProbe()
		if err != nil {
			log.Printf("MP3 encoder unavailable; generated audio will remain WAV: %v", err)
		}
	default:
		return errors.New("WORDY_AUDIO_FORMAT must be mp3 or wav")
	}
	var workers sync.WaitGroup
	workers.Go(func() { media.run(workerCtx) })
	workers.Go(func() { media.runBatches(workerCtx) })
	workers.Go(func() { media.runTranscodes(workerCtx) })
	mux := http.NewServeMux()
	privateMux := http.NewServeMux()
	adminMux := http.NewServeMux()
	auth := newAuth(database)
	auth.routes(mux)
	auth.adminUserRoutes(adminMux)
	auth.adminAuditRoutes(adminMux)
	newMailService(auth, directory).routes(adminMux)
	auth.adminLibraryRoutes(adminMux)
	auth.adminCollectionExportRoutes(adminMux)
	auth.libraryRoutes(privateMux)
	auth.accountRoutes(privateMux)
	auth.learnerRoutes(privateMux)
	auth.collectionExportRoutes(privateMux)
	database.routes(privateMux)
	database.collectionRoutes(privateMux)
	database.practiceRoutes(privateMux)
	database.assignmentRoutes(privateMux)
	database.reviewRoutes(privateMux, time.Now)
	database.dailySettingsRoutes(privateMux)
	database.cardFavoriteRoutes(privateMux)
	database.reportRoutes(privateMux)
	dict, dictionaryErr := openDictionary(filepath.Join(directory, "dictionary"))
	if dictionaryErr != nil {
		log.Printf("Offline dictionary unavailable (run make setup-dictionary): %v", dictionaryErr)
	}
	dict.routes(privateMux, "/api")
	dict.routes(adminMux, "/api/admin")
	auth.importRoutes(privateMux, dict)
	auth.adminImportRoutes(adminMux, dict)
	media.routes(privateMux)
	newFamilyBackupService(database, media).routes(privateMux)
	media.previewRoutes(adminMux, "/api/admin/media")
	media.transcodeAdminRoutes(adminMux)
	media.adminSettingsRoutes(adminMux)
	media.batchRoutes(adminMux)
	// 旧音频代理路由已下线（见 R05）：不再注册 /api/pronunciation 与 /api/audio，
	// pronunciation.go 代码保留一版观察；请求经下方 /api/ 鉴权后返回 404/403/401，不回退前端 HTML。
	mux.Handle("/api/admin/", auth.requireAdmin(adminMux))
	mux.Handle("/api/", auth.require(privateMux))
	mux.HandleFunc("GET /api/health", func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(writer, 200, map[string]string{"status": "ok"})
	})
	// 链序 Handler = gate → requestLog → localOnly → mux：日志在 gate 之内，
	// 已接受请求受排空保护；排空拒绝的 503 不记录（见 request_log.go 说明）。
	requestLogger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	gate := &drainGate{next: requestLogMiddleware(localOnly(mux), requestLogger)}
	mux.HandleFunc("GET /api/ready", readyHandler(database, gate))
	mux.Handle("/", frontendHandler("dist"))
	listen := os.Getenv("WORDY_LISTEN_ADDR")
	if listen == "" {
		listen = "127.0.0.1:8080"
	}
	server := &http.Server{Addr: listen, Handler: gate, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	log.Printf("Wordy API listening at http://%s", server.Addr)
	if err := serveUntilStopped(signalCtx, server, gate); err != nil {
		// 排空失败或监听失败：仍可能有在途 handler 在用数据库/字典。
		// 不走 defer 关闭（跳过 Close），记录后以非零码退出，OS 收尾并靠 WAL 恢复。
		log.Printf("HTTP serve stopped with error: %v", err)
		skipClose = true
		return err
	}
	// 排空已完成（或超时已记录并在上一步返回）：先停后台 worker，再停本地 TTS，
	// defer 随后按序关字典与数据库。
	stopWorkers()
	if err := waitWithTimeout(&workers, 10*time.Second); err != nil {
		log.Printf("后台 worker 停止超时: %v", err)
		skipClose = true
		return err
	}
	stopTTS()
	if ttsStarted {
		if err := waitWithTimeout(&ttsWorkers, ttsStopTimeout); err != nil {
			log.Printf("本地 TTS 子进程停止超时: %v", err)
			return err
		}
	}
	return nil
}

func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		writer.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		writer.Header().Set("Referrer-Policy", "same-origin")
		host, err := url.Parse("http://" + request.Host)
		validHost := err == nil && host.User == nil && (host.Hostname() == "localhost" || host.Hostname() == "127.0.0.1" || host.Hostname() == "::1")
		for _, configured := range strings.Split(os.Getenv("WORDY_ALLOWED_ORIGINS"), ",") {
			if origin, err := url.Parse(strings.TrimSpace(configured)); err == nil && (origin.Scheme == "http" || origin.Scheme == "https") && origin.Host != "" && strings.EqualFold(request.Host, origin.Host) {
				validHost = true
			}
		}
		if !validHost {
			http.Error(writer, "host not allowed", 403)
			return
		}
		origin := request.Header.Get("Origin")
		if origin == "" && request.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(writer, "cross-site request not allowed", 403)
			return
		}
		allowed := origin == "" || origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173" || origin == "http://localhost:8080" || origin == "http://127.0.0.1:8080"
		if parsed, err := url.Parse(origin); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1") {
			_, port, _ := net.SplitHostPort(request.Host)
			allowed = allowed || parsed.Port() == port
		}
		for _, configured := range strings.Split(os.Getenv("WORDY_ALLOWED_ORIGINS"), ",") {
			if configured != "" && origin == strings.TrimSpace(configured) {
				allowed = true
			}
		}
		if !allowed {
			http.Error(writer, "origin not allowed", 403)
			return
		}
		if origin != "" {
			writer.Header().Set("Access-Control-Allow-Origin", origin)
			writer.Header().Set("Vary", "Origin")
		}
		writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Wordy-Account")
		writer.Header().Set("Access-Control-Expose-Headers", mailRecordHeaderID+", "+requestLogHeader)
		writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		if request.Method == "OPTIONS" {
			writer.WriteHeader(204)
			return
		}
		if strings.HasPrefix(request.URL.Path, "/api/") {
			writer.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(writer, request)
	})
}
func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}
func readJSON(writer http.ResponseWriter, request *http.Request, value any) error {
	return readLimitedJSON(writer, request, value, 4<<20)
}
func readLimitedJSON(writer http.ResponseWriter, request *http.Request, value any, limit int64) error {
	request.Body = http.MaxBytesReader(writer, request.Body, limit)
	decoder := json.NewDecoder(request.Body)
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err
		}
		return errors.New("expected one JSON value")
	}
	return nil
}
