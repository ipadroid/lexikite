package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDrainGateRejectsAfterStop(t *testing.T) {
	calls := 0
	gate := &drainGate{next: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls++
		writer.WriteHeader(http.StatusOK)
	})}
	recorder := httptest.NewRecorder()
	gate.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK || calls != 1 {
		t.Fatalf("正常请求应放行: code=%d calls=%d", recorder.Code, calls)
	}
	gate.stop()
	recorder = httptest.NewRecorder()
	gate.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("停止接收后应返回 503, got %d", recorder.Code)
	}
	if got := recorder.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After 应为 5, got %q", got)
	}
	if calls != 1 {
		t.Fatalf("停止后不应调用下游 handler, calls=%d", calls)
	}
}

func TestDrainGateWaitsForInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	gate := &drainGate{next: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(entered)
		<-release
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("done"))
	})}
	done := make(chan struct{})
	recorder := httptest.NewRecorder()
	go func() {
		defer close(done)
		gate.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("在途请求未进入 handler")
	}
	gate.stop()
	waitCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	waitErr := make(chan error, 1)
	go func() { waitErr <- gate.wait(waitCtx) }()
	select {
	case err := <-waitErr:
		t.Fatalf("在途请求未释放时 wait 不应返回, err=%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-waitErr:
		if err != nil {
			t.Fatalf("在途请求完成后 wait 应成功, err=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("释放后 wait 未返回")
	}
	<-done
	if recorder.Code != http.StatusOK {
		t.Fatalf("在途响应应完整, code=%d", recorder.Code)
	}
}

func TestDrainGateWaitTimeout(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	gate := &drainGate{next: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(entered)
		<-release
		writer.WriteHeader(http.StatusOK)
	})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		gate.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("在途请求未进入 handler")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := gate.wait(ctx); err == nil {
		t.Fatal("超时后 wait 应返回错误")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("释放后在途请求未完成")
	}
}

func TestTTSRestartDelaySequence(t *testing.T) {
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
	for attempt, expected := range want {
		if got := ttsRestartDelay(attempt); got != expected {
			t.Errorf("attempt=%d: got %s want %s", attempt, got, expected)
		}
	}
	if got := ttsRestartDelay(-3); got != time.Second {
		t.Errorf("负 attempt 应回退到 1s, got %s", got)
	}
}

func TestTTSBackoffTrackerResetAfterStableRun(t *testing.T) {
	var tracker ttsBackoffTracker
	if got := tracker.delayForRun(time.Second); got != time.Second {
		t.Fatalf("首次失败 delay=%s want 1s", got)
	}
	if got := tracker.delayForRun(time.Second); got != 2*time.Second {
		t.Fatalf("第二次失败 delay=%s want 2s", got)
	}
	if got := tracker.delayForRun(29 * time.Second); got != 4*time.Second {
		t.Fatalf("未满 30 秒不应重置, delay=%s want 4s", got)
	}
	if got := tracker.delayForRun(30 * time.Second); got != time.Second {
		t.Fatalf("运行满 30 秒应重置, delay=%s want 1s", got)
	}
	if got := tracker.delayForRun(time.Second); got != 2*time.Second {
		t.Fatalf("重置后应从 1s 重新递增, delay=%s want 2s", got)
	}
}

func TestTTSSupervisorRestartsWithBackoffAndStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Unix(1_700_000_000, 0)
	var runs atomic.Int32
	var delays []time.Duration
	supervisor := &ttsSupervisor{
		runOnce: func(runCtx context.Context) error {
			runs.Add(1)
			now = now.Add(time.Second)
			return errors.New("进程退出")
		},
		now: func() time.Time { return now },
		sleep: func(sleepCtx context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			if len(delays) == 3 {
				cancel()
				return sleepCtx.Err()
			}
			return nil
		},
		logf: func(string, ...any) {},
	}
	supervisor.run(ctx)
	if got := runs.Load(); got != 3 {
		t.Fatalf("应重启 3 次进程（首次启动+2 次重启后第三次退出进入睡眠）, runs=%d", got)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for i, expected := range want {
		if delays[i] != expected {
			t.Fatalf("delays[%d]=%s want %s (all=%v)", i, delays[i], expected, delays)
		}
	}
}

func TestTTSSupervisorNoRestartAfterCancelDuringRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs atomic.Int32
	sleeps := 0
	supervisor := &ttsSupervisor{
		runOnce: func(runCtx context.Context) error {
			runs.Add(1)
			cancel()
			return errors.New("被终止")
		},
		now:   time.Now,
		sleep: func(context.Context, time.Duration) error { sleeps++; return nil },
		logf:  func(string, ...any) {},
	}
	supervisor.run(ctx)
	if runs.Load() != 1 || sleeps != 0 {
		t.Fatalf("ctx 取消后不应重启: runs=%d sleeps=%d", runs.Load(), sleeps)
	}
}

func TestShouldLaunchLocalTTS(t *testing.T) {
	if shouldLaunchLocalTTS("http://127.0.0.1:8861") {
		t.Fatal("WORDY_TTS_URL 已设置时绝不拉起本地子进程")
	}
	if !shouldLaunchLocalTTS("") || !shouldLaunchLocalTTS("  ") {
		t.Fatal("WORDY_TTS_URL 未设置时应走本地拉起路径")
	}
}

func TestStartLocalTTSSkipsWhenExternalURLConfigured(t *testing.T) {
	var runs atomic.Int32
	var wg sync.WaitGroup
	started := startLocalTTS(context.Background(), "http://127.0.0.1:8861", filepath.Join(t.TempDir(), "missing"), nil, func(context.Context) error {
		runs.Add(1)
		return nil
	}, &wg)
	if started {
		t.Fatal("WORDY_TTS_URL 已设（生产 systemd 模式）不应启动本地 supervisor")
	}
	if runs.Load() != 0 {
		t.Fatalf("不应拉起子进程, runs=%d", runs.Load())
	}
}

func TestStartLocalTTSMissingBinaryAndPresentBinary(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	if startLocalTTS(context.Background(), "", filepath.Join(dir, "missing"), nil, func(context.Context) error { return nil }, &wg) {
		t.Fatal("二进制不存在时不应启动 supervisor")
	}
	binary := filepath.Join(dir, "fake-tts")
	if err := os.WriteFile(binary, []byte("fake"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	var wg2 sync.WaitGroup
	if !startLocalTTS(ctx, "", binary, nil, func(runCtx context.Context) error {
		started <- struct{}{}
		<-runCtx.Done()
		return runCtx.Err()
	}, &wg2) {
		t.Fatal("URL 未设且二进制存在时应启动 supervisor")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor 未拉起进程")
	}
	cancel()
	if err := waitWithTimeout(&wg2, 2*time.Second); err != nil {
		t.Fatalf("取消后 supervisor 应停止: %v", err)
	}
}

func TestReadyHandlerDBUnavailable(t *testing.T) {
	database, _ := testStore(t)
	_ = database.Close()
	gate := &drainGate{next: http.NotFoundHandler()}
	recorder := httptest.NewRecorder()
	readyHandler(database, gate).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/ready", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("DB 不可用时 /api/ready 应 503, got %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestReadyHandlerOKAndDraining(t *testing.T) {
	database, _ := testStore(t)
	gate := &drainGate{next: http.NotFoundHandler()}
	handler := readyHandler(database, gate)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/ready", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"ready"`) {
		t.Fatalf("DB 可用时应 200 ready, code=%d body=%s", recorder.Code, recorder.Body.String())
	}
	gate.stop()
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/ready", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("排空中应 503, got %d", recorder.Code)
	}
}

// TestServeUntilStoppedDrainsInFlightRequest 适配说明：公开 serveUntilStopped 内部以
// server.ListenAndServe 按 Addr 监听；测试若先探空闲端口再绑定存在竞态，故注入
// server.Serve(已绑定的临时监听器)，与公开入口共用同一排空实现 (serveUntilStoppedWithServe)。
func TestServeUntilStoppedDrainsInFlightRequest(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	gate := &drainGate{next: http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		close(entered)
		<-release
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("slow-done"))
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: gate}
	signalCtx, cancelSignal := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- serveUntilStoppedWithServe(signalCtx, server, gate, func() error {
			return server.Serve(listener)
		}, drainTimeouts{shutdown: 5 * time.Second, wait: 2 * time.Second})
	}()
	type httpResult struct {
		status int
		body   string
		err    error
	}
	resultCh := make(chan httpResult, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String() + "/")
		if err != nil {
			resultCh <- httpResult{err: err}
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		resultCh <- httpResult{status: resp.StatusCode, body: string(body)}
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("慢请求未进入 handler")
	}
	cancelSignal()
	select {
	case err := <-serveDone:
		t.Fatalf("在途请求完成前不应停止服务, err=%v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case result := <-resultCh:
		if result.err != nil || result.status != http.StatusOK || result.body != "slow-done" {
			t.Fatalf("慢请求应完整完成: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("慢请求未完成")
	}
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("排空完成后 serve 应成功返回, err=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("排空后 serve 未返回")
	}
	recorder := httptest.NewRecorder()
	gate.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("停止后新请求应 503, got %d", recorder.Code)
	}
}
