package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testRequestLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func parseRequestLogs(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %v\n%s", err, line)
		}
		records = append(records, record)
	}
	return records
}

// route 必须是 ServeMux 模板（含 {id} 占位），不得出现原始路径中的真实 ID；
// status/duration/request_id 字段必须存在，且日志不得含密码、Cookie、答案、姓名、完整 IP。
func TestRequestLogMiddlewareRecordsTemplateStatusAndDurationWithoutSecrets(t *testing.T) {
	var buf bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/cards/{id}/answer", func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusCreated)
	})
	handler := requestLogMiddleware(mux, testRequestLogger(&buf))

	body := strings.NewReader(`{"password":"SECRET_PASSWORD_VALUE","answer":"SECRET_ANSWER_VALUE","childName":"SECRET_CHILD_NAME"}`)
	request := httptest.NewRequest(http.MethodPost, "/api/cards/secret-card-id-123/answer", body)
	request.Header.Set("Authorization", "Bearer SECRET_TOKEN_VALUE")
	request.Header.Set("Cookie", "wordy_session=SECRET_COOKIE_VALUE")
	request.RemoteAddr = "198.51.100.23:45678"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", recorder.Code)
	}
	headerID := recorder.Header().Get("X-Request-Id")
	if headerID == "" {
		t.Fatal("response missing X-Request-Id header")
	}
	records := parseRequestLogs(t, &buf)
	if len(records) != 1 {
		t.Fatalf("log records = %d, want 1: %s", len(records), buf.String())
	}
	record := records[0]
	if record["msg"] != "http_request" {
		t.Errorf("msg = %v, want http_request", record["msg"])
	}
	if record["route"] != "POST /api/cards/{id}/answer" {
		t.Errorf("route = %v, want 路由模板", record["route"])
	}
	if record["method"] != http.MethodPost {
		t.Errorf("method = %v, want POST", record["method"])
	}
	if record["status"] != float64(http.StatusCreated) {
		t.Errorf("status = %v, want 201", record["status"])
	}
	if _, ok := record["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms missing or not numeric: %v", record["duration_ms"])
	}
	if record["request_id"] != headerID {
		t.Errorf("request_id = %v, want 与响应头一致的 %q", record["request_id"], headerID)
	}
	if record["loopback"] != false {
		t.Errorf("loopback = %v, want false（198.51.100.23 非环回）", record["loopback"])
	}
	for _, secret := range []string{
		"SECRET_PASSWORD_VALUE", "SECRET_TOKEN_VALUE", "SECRET_COOKIE_VALUE",
		"SECRET_ANSWER_VALUE", "SECRET_CHILD_NAME", "secret-card-id-123", "198.51.100.23",
		"Authorization", "Cookie",
	} {
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log output contains forbidden content %q:\n%s", secret, buf.String())
		}
	}
}

// 客户端传入的 X-Request-ID 默认不信任：服务端另行生成，外部值不得回写到响应头或日志。
func TestRequestLogMiddlewareIgnoresClientRequestID(t *testing.T) {
	var buf bytes.Buffer
	handler := requestLogMiddleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}), testRequestLogger(&buf))

	request := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	request.Header.Set("X-Request-ID", "client-supplied-forged-id-1234567890")
	request.RemoteAddr = "127.0.0.1:54321"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	got := recorder.Header().Get("X-Request-Id")
	if got == "" || got == "client-supplied-forged-id-1234567890" {
		t.Fatalf("X-Request-Id = %q, want 服务端生成且不同于客户端传入值", got)
	}
	if strings.Contains(buf.String(), "client-supplied-forged-id-1234567890") {
		t.Errorf("log contains client-supplied request id:\n%s", buf.String())
	}
	records := parseRequestLogs(t, &buf)
	if len(records) != 1 || records[0]["request_id"] != got {
		t.Fatalf("log request_id mismatch: %v", records)
	}
	if records[0]["loopback"] != true {
		t.Errorf("loopback = %v, want true（127.0.0.1）", records[0]["loopback"])
	}
	// 无 ServeMux 模板时 route 记 unmatched，绝不回退原始路径。
	if records[0]["route"] != "unmatched" {
		t.Errorf("route = %v, want unmatched", records[0]["route"])
	}
}

// 未匹配路由不得把含 ID 的原始路径写进日志。
func TestRequestLogMiddlewareUnmatchedRouteDoesNotLeakPath(t *testing.T) {
	var buf bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusOK)
	})
	handler := requestLogMiddleware(mux, testRequestLogger(&buf))

	request := httptest.NewRequest(http.MethodGet, "/api/cards/secret-other-id-999", nil)
	request.RemoteAddr = "127.0.0.1:54321"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if strings.Contains(buf.String(), "secret-other-id-999") {
		t.Errorf("log leaked raw path id:\n%s", buf.String())
	}
	records := parseRequestLogs(t, &buf)
	if len(records) != 1 || records[0]["route"] != "unmatched" {
		t.Fatalf("route = %v, want unmatched", records)
	}
	if records[0]["status"] != float64(http.StatusNotFound) {
		t.Errorf("status = %v, want 404", records[0]["status"])
	}
}

// handler 不显式 WriteHeader 时 status 应记为隐式 200。
func TestRequestLogMiddlewareImplicitOK(t *testing.T) {
	var buf bytes.Buffer
	handler := requestLogMiddleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte("ok"))
	}), testRequestLogger(&buf))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/x", nil))

	records := parseRequestLogs(t, &buf)
	if len(records) != 1 || records[0]["status"] != float64(http.StatusOK) {
		t.Fatalf("status = %v, want 200", records)
	}
}

// 与 drainGate 的链关系：日志中间件在 gate 之内，排空拒绝的请求不进日志中间件
// （不记录、无 requestId 响应头），已接受的请求正常记录。
func TestRequestLogInsideDrainGateSkipsRejectedRequests(t *testing.T) {
	var buf bytes.Buffer
	gate := &drainGate{next: requestLogMiddleware(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}), testRequestLogger(&buf))}

	before := httptest.NewRecorder()
	gate.ServeHTTP(before, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if before.Code != http.StatusOK || before.Header().Get("X-Request-Id") == "" {
		t.Fatalf("accepted request: code=%d requestId=%q", before.Code, before.Header().Get("X-Request-Id"))
	}
	if len(parseRequestLogs(t, &buf)) != 1 {
		t.Fatalf("accepted request should be logged once:\n%s", buf.String())
	}

	gate.stop()
	buf.Reset()
	after := httptest.NewRecorder()
	gate.ServeHTTP(after, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if after.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining request code = %d, want 503", after.Code)
	}
	if after.Header().Get("X-Request-Id") != "" {
		t.Errorf("draining rejection must not carry request id, got %q", after.Header().Get("X-Request-Id"))
	}
	if strings.TrimSpace(buf.String()) != "" {
		t.Errorf("draining rejection must not be logged, got:\n%s", buf.String())
	}
}
