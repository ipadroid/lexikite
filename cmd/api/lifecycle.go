package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// drainGate 在停止接收后拒绝新请求，并等待已进入的在途 handler 完成。
// mutex 保证 stop 之后不再有新的 active.Add，避免 WaitGroup 误用。
type drainGate struct {
	mu       sync.Mutex
	stopping bool
	active   sync.WaitGroup
	next     http.Handler
}

func (gate *drainGate) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	gate.mu.Lock()
	if gate.stopping {
		gate.mu.Unlock()
		writer.Header().Set("Retry-After", "5")
		http.Error(writer, "服务正在重启", http.StatusServiceUnavailable)
		return
	}
	gate.active.Add(1)
	gate.mu.Unlock()
	defer gate.active.Done()
	next := gate.next
	if next == nil {
		next = http.NotFoundHandler()
	}
	next.ServeHTTP(writer, request)
}

func (gate *drainGate) stop() {
	gate.mu.Lock()
	gate.stopping = true
	gate.mu.Unlock()
}

func (gate *drainGate) isStopping() bool {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return gate.stopping
}

func (gate *drainGate) wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		gate.active.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type drainTimeouts struct {
	shutdown time.Duration
	wait     time.Duration
}

var defaultDrainTimeouts = drainTimeouts{shutdown: 10 * time.Second, wait: 3 * time.Second}

// serveUntilStopped 同步等待信号或监听失败：先停止 gate、再 Shutdown 排空，
// 最后等待 gate 中登记的在途 handler。若等待超时返回错误，调用方不应关闭
// 数据库/字典（进程退出后由 OS 收尾、WAL 恢复），避免在 handler 仍工作时关库。
func serveUntilStopped(signalCtx context.Context, server *http.Server, gate *drainGate) error {
	return serveUntilStoppedWithServe(signalCtx, server, gate, server.ListenAndServe, defaultDrainTimeouts)
}

func serveUntilStoppedWithServe(signalCtx context.Context, server *http.Server, gate *drainGate, serve func() error, timeouts drainTimeouts) error {
	if gate == nil {
		gate = &drainGate{next: server.Handler}
	}
	errCh := make(chan error, 1)
	go func() { errCh <- serve() }()
	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-signalCtx.Done():
	}
	gate.stop()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), timeouts.shutdown)
	err := server.Shutdown(shutdownCtx)
	cancelShutdown()
	if err != nil {
		log.Printf("HTTP drain timed out: %v", err)
		_ = server.Close()
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), timeouts.wait)
	defer cancelWait()
	if err := gate.wait(waitCtx); err != nil {
		return err
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

func waitWithTimeout(workers *sync.WaitGroup, timeout time.Duration) error {
	if workers == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return errors.New("等待后台任务停止超时")
	}
}

// readyHandler 实现 GET /api/ready：数据库可用且未排空返回 200，否则 503。
// TTS 不可用仅是降级，不阻断就绪（教材/学习仍可用），故不纳入判定。
type readyDB interface {
	PingContext(ctx context.Context) error
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readyHandler(database readyDB, gate *drainGate) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if gate != nil && gate.isStopping() {
			writeJSON(writer, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
		if database == nil {
			writeJSON(writer, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
		ctx, cancel := context.WithTimeout(request.Context(), 500*time.Millisecond)
		defer cancel()
		if err := database.PingContext(ctx); err != nil {
			writeJSON(writer, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
		var one int
		if err := database.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
			writeJSON(writer, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
		writeJSON(writer, http.StatusOK, map[string]string{"status": "ready"})
	}
}

const (
	ttsBackoffBase = time.Second
	ttsBackoffMax  = 30 * time.Second
	ttsStableRun   = 30 * time.Second
	ttsStopTimeout = 7 * time.Second
)

// ttsRestartDelay 返回第 attempt 次失败后的退避：1/2/4/8/16/30 秒上限。
func ttsRestartDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	delay := ttsBackoffBase
	for i := 0; i < attempt && delay < ttsBackoffMax; i++ {
		delay *= 2
	}
	if delay > ttsBackoffMax {
		delay = ttsBackoffMax
	}
	return delay
}

type ttsBackoffTracker struct {
	failures int
}

// delayForRun 按本次子进程运行时间计算下一次重启退避；运行满 30 秒视为稳定，先重置再返回 1 秒。
func (tracker *ttsBackoffTracker) delayForRun(runtime time.Duration) time.Duration {
	if runtime >= ttsStableRun {
		tracker.failures = 0
	}
	delay := ttsRestartDelay(tracker.failures)
	tracker.failures++
	return delay
}

// shouldLaunchLocalTTS：WORDY_TTS_URL 已设置即生产 systemd 托管模式，绝不拉起本地子进程。
func shouldLaunchLocalTTS(configuredURL string) bool {
	return strings.TrimSpace(configuredURL) == ""
}

type ttsSupervisor struct {
	runOnce func(ctx context.Context) error
	now     func() time.Time
	sleep   func(ctx context.Context, delay time.Duration) error
	tracker ttsBackoffTracker
	logf    func(format string, args ...any)
}

func (supervisor *ttsSupervisor) run(ctx context.Context) {
	if supervisor.runOnce == nil {
		return
	}
	now := supervisor.now
	if now == nil {
		now = time.Now
	}
	sleep := supervisor.sleep
	if sleep == nil {
		sleep = func(sleepCtx context.Context, delay time.Duration) error {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-sleepCtx.Done():
				return sleepCtx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	logf := supervisor.logf
	if logf == nil {
		logf = log.Printf
	}
	for {
		if ctx.Err() != nil {
			return
		}
		start := now()
		err := supervisor.runOnce(ctx)
		runtime := now().Sub(start)
		if ctx.Err() != nil {
			// 停机取消后不再重启（原行为亦在 ctx 取消时不记录 TTS 退出日志）。
			return
		}
		delay := supervisor.tracker.delayForRun(runtime)
		if err != nil {
			logf("TTS stopped: %v; restarting in %s", err, delay)
		} else {
			logf("TTS exited; restarting in %s", delay)
		}
		if err := sleep(ctx, delay); err != nil {
			return
		}
	}
}

// startLocalTTS 仅在本地模式（未设置 WORDY_TTS_URL）且二进制存在时启动 supervisor goroutine。
// 返回是否已启动。生产 systemd 已设 WORDY_TTS_URL 时在 stat 检查前直接返回。
func startLocalTTS(ctx context.Context, configuredURL, binary string, args []string, runOnce func(context.Context) error, workers *sync.WaitGroup) bool {
	if !shouldLaunchLocalTTS(configuredURL) {
		return false
	}
	if _, err := os.Stat(binary); err != nil {
		log.Printf("TTS executable missing: %s; run make setup-go-tts or set WORDY_TTS_PROVIDER=python", binary)
		return false
	}
	if runOnce == nil {
		runOnce = func(runCtx context.Context) error {
			return runLocalTTSOnce(runCtx, binary, args)
		}
	}
	supervisor := &ttsSupervisor{runOnce: runOnce}
	if workers != nil {
		workers.Go(func() { supervisor.run(ctx) })
	} else {
		go supervisor.run(ctx)
	}
	return true
}

func runLocalTTSOnce(ctx context.Context, binary string, args []string) error {
	command := exec.CommandContext(ctx, binary, args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	configureTTSCommand(command)
	if err := command.Start(); err != nil {
		return err
	}
	return command.Wait()
}
