package main

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// requestLogHeader 是服务端生成并回写给客户端的请求标识头。
const requestLogHeader = "X-Request-Id"

// requestLogMiddleware 记录请求级结构化日志（slog JSON）：
// 只记录 method、route 模板、status、duration_ms、request_id 与 loopback 粗粒度标记。
// 绝不记录请求体、Authorization/Cookie、密码、完整答案、孩子姓名、查询串、
// 完整 IP 与原始路径（含 ID），避免敏感内容进入日志或被伪造关联。
//
// requestId 策略：默认不信任客户端传入的 X-Request-ID（即便格式合法也覆盖），
// 服务端用 crypto/rand 生成 32 位十六进制 ID 并回写响应头 X-Request-Id，
// 下游请求头中的该字段一并删除，防止后续 handler 误用外部值。
//
// 与 drainGate 的链关系（见 main.go）：Handler = gate → requestLog → localOnly → mux，
// 日志中间件在 gate 之内：已接受请求受排空等待保护，日志写完才向 gate.Done 汇报；
// 排空期间 gate 直接拒绝的 503 不进日志中间件（不记录、无 requestId 头），
// 避免停机窗口的日志刷屏与伪造模板污染，代价是这部分拒绝无法在结构化日志中检索。
func requestLogMiddleware(next http.Handler, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestID := newRequestLogID()
		writer.Header().Set(requestLogHeader, requestID)
		request.Header.Del(requestLogHeader)
		start := time.Now()
		recorder := &requestLogRecorder{ResponseWriter: writer, status: http.StatusOK}
		next.ServeHTTP(recorder, request)

		route := request.Pattern
		if route == "" {
			route = "unmatched"
		}
		level := slog.LevelInfo
		if recorder.status >= 500 {
			level = slog.LevelError
		}
		logger.Log(request.Context(), level, "http_request",
			slog.String("request_id", requestID),
			slog.String("method", request.Method),
			slog.String("route", route),
			slog.Int("status", recorder.status),
			slog.Float64("duration_ms", float64(time.Since(start))/float64(time.Millisecond)),
			slog.Bool("loopback", isLoopbackRemote(request.RemoteAddr)),
		)
	})
}

func newRequestLogID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		// crypto/rand 失败极罕见；退化为时间派生值仍保证头存在且不回退到客户端值。
		return hex.EncodeToString([]byte{byte(time.Now().UnixNano() >> 40), byte(time.Now().UnixNano() >> 32),
			byte(time.Now().UnixNano() >> 24), byte(time.Now().UnixNano() >> 16),
			byte(time.Now().UnixNano() >> 8), byte(time.Now().UnixNano())})
	}
	return hex.EncodeToString(bytes[:])
}

// isLoopbackRemote 只回答来源是否环回（粗粒度），不返回、不记录完整 IP。
func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// requestLogRecorder 捕获状态码，同时透传 Flush（若底层支持）并提供 Unwrap，
// 避免破坏 http.ResponseController 与流式写入。
type requestLogRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (recorder *requestLogRecorder) WriteHeader(status int) {
	if recorder.wrote {
		return
	}
	recorder.wrote = true
	recorder.status = status
	recorder.ResponseWriter.WriteHeader(status)
}

func (recorder *requestLogRecorder) Write(data []byte) (int, error) {
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}
	return recorder.ResponseWriter.Write(data)
}

func (recorder *requestLogRecorder) Flush() {
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}
	if flusher, ok := recorder.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (recorder *requestLogRecorder) Unwrap() http.ResponseWriter {
	return recorder.ResponseWriter
}
