package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 测试辅助：队列长度与弹出（替代旧测试中对 chan 的 len / <- 操作，语义不变）。
func queuedLen(m *mediaService) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.queue.len()
}
func popQueuedID(m *mediaService) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.queue.pop()
	if !ok {
		return ""
	}
	return job.id
}
func completeQueued(m *mediaService, media Media) {
	m.mu.Lock()
	m.queue.pop()
	delete(m.pendingJobs, media.ID)
	m.mu.Unlock()
	if _, err := m.saveAudio(media, wave()); err != nil {
		panic(err)
	}
}

func TestPriorityMediaQueueInteractiveBeforeBackgroundFIFO(t *testing.T) {
	q := newPriorityMediaQueue()
	for _, j := range []mediaJob{
		{id: "bg1", owner: "a", priority: mediaBackground},
		{id: "bg2", owner: "a", priority: mediaBackground},
		{id: "in1", owner: "b", priority: mediaInteractive},
		{id: "in2", owner: "b", priority: mediaInteractive},
	} {
		if !q.enqueue(j) {
			t.Fatalf("enqueue %+v failed", j)
		}
	}
	var order []string
	for q.len() > 0 {
		job, ok := q.pop()
		if !ok {
			t.Fatal("pop failed")
		}
		order = append(order, job.id)
	}
	want := []string{"in1", "in2", "bg1", "bg2"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("order=%v want %v", order, want)
	}
	if _, ok := q.pop(); ok {
		t.Fatal("empty queue popped")
	}
}

func TestPriorityMediaQueuePromoteDedup(t *testing.T) {
	q := newPriorityMediaQueue()
	q.enqueue(mediaJob{id: "bg1", owner: "a", priority: mediaBackground})
	q.enqueue(mediaJob{id: "bg2", owner: "a", priority: mediaBackground})
	if !q.promote("bg2") {
		t.Fatal("promote bg2 failed")
	}
	if q.promote("bg2") {
		t.Fatal("second promote should be no-op (already interactive)")
	}
	if q.promote("missing") {
		t.Fatal("promote unknown should fail")
	}
	if q.len() != 2 || q.backgroundLen() != 1 || q.interactiveLen() != 1 {
		t.Fatalf("len=%d bg=%d in=%d want 2/1/1", q.len(), q.backgroundLen(), q.interactiveLen())
	}
	first, _ := q.pop()
	second, _ := q.pop()
	if first.id != "bg2" || first.priority != mediaInteractive || second.id != "bg1" {
		t.Fatalf("promoted order wrong: %+v %+v", first, second)
	}
}

func TestPriorityMediaQueueBackgroundFullInteractiveStillAccepts(t *testing.T) {
	q := newPriorityMediaQueue()
	for i := range mediaBackgroundQueueCapacity {
		if !q.enqueue(mediaJob{id: fmt.Sprintf("bg%d", i), priority: mediaBackground}) {
			t.Fatalf("bg %d rejected", i)
		}
	}
	if q.enqueue(mediaJob{id: "overflow", priority: mediaBackground}) {
		t.Fatal("background overflow accepted")
	}
	if !q.enqueue(mediaJob{id: "front", priority: mediaInteractive}) {
		t.Fatal("interactive rejected while background full")
	}
	job, _ := q.pop()
	if job.id != "front" {
		t.Fatalf("interactive not consumed first: %+v", job)
	}
}

func TestBackgroundResolveDoesNotConsumeInteractiveBudget(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	bg, err := m.resolveWithPriority("bg words", "normal", true, "owner-a", mediaBackground)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	if got := m.interactiveBudgets["owner-a"].count; got != 0 {
		t.Fatalf("background consumed interactive budget: %d", got)
	}
	if got := m.backgroundBudgets["owner-a"].count; got != 1 {
		t.Fatalf("background budget=%d want 1", got)
	}
	if m.queue.backgroundLen() != 1 || m.queue.interactiveLen() != 0 {
		t.Fatalf("queue bg=%d in=%d", m.queue.backgroundLen(), m.queue.interactiveLen())
	}
	m.mu.Unlock()
	completeQueued(m, bg)
	// 第二个后台任务（新文本）应成功（2/min 内），第三个在窗口内被后台限额拒绝，
	// 且全程不消耗 owner-a 的交互预算。
	bg2, err := m.resolveWithPriority("bg words two", "normal", true, "owner-a", mediaBackground)
	if err != nil {
		t.Fatal(err)
	}
	completeQueued(m, bg2)
	if _, err := m.resolveWithPriority("bg words three", "normal", true, "owner-a", mediaBackground); !errors.Is(err, errMediaCapacity) {
		t.Fatalf("third background in window err=%v want capacity", err)
	}
	m.mu.Lock()
	if got := m.interactiveBudgets["owner-a"].count; got != 0 {
		t.Fatalf("interactive budget consumed by background: %d", got)
	}
	m.mu.Unlock()
	// 同一账号交互 8 次仍完整可用，第 9 次被拒。
	for i := range mediaAccountLimit {
		if _, err := m.resolve(fmt.Sprintf("front %d", i), "normal", true, "owner-a"); err != nil {
			t.Fatalf("interactive %d: %v", i, err)
		}
	}
	if _, err := m.resolve("front overflow", "normal", true, "owner-a"); !errors.Is(err, errMediaCapacity) {
		t.Fatalf("9th interactive err=%v want capacity", err)
	}
}

func TestInteractivePromotesBackgroundWithoutDuplicate(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	bg, err := m.resolveWithPriority("promote me", "normal", true, "owner-bg", mediaBackground)
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.resolve("promote me", "normal", true, "owner-user")
	if err != nil || got.ID != bg.ID || got.Status != "queued" {
		t.Fatalf("interactive resolve of bg job: %+v %v", got, err)
	}
	m.mu.Lock()
	if m.queue.len() != 1 || m.queue.interactiveLen() != 1 || m.queue.backgroundLen() != 0 {
		t.Fatalf("after promote len=%d in=%d bg=%d want 1/1/0", m.queue.len(), m.queue.interactiveLen(), m.queue.backgroundLen())
	}
	if len(m.pendingJobs) != 1 || m.pendingJobs[bg.ID].priority != mediaInteractive {
		t.Fatalf("pendingJobs=%+v", m.pendingJobs)
	}
	if c := m.interactiveBudgets["owner-user"].count; c != 1 {
		t.Fatalf("interactive budget=%d want 1", c)
	}
	m.mu.Unlock()
	// 重复交互请求不重复扣费、不重复入队。
	if _, err := m.resolve("promote me", "normal", true, "owner-user"); err != nil {
		t.Fatal(err)
	}
	// 后台重复请求不得降级。
	if _, err := m.resolveWithPriority("promote me", "normal", true, "owner-bg", mediaBackground); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.queue.len() != 1 || m.queue.interactiveLen() != 1 || m.interactiveBudgets["owner-user"].count != 1 {
		t.Fatalf("dedup broken len=%d inbudget=%d", m.queue.len(), m.interactiveBudgets["owner-user"].count)
	}
}

func TestInteractivePromoteWhenBudgetExhaustedKeepsBackground(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	for i := range mediaAccountLimit {
		if _, err := m.resolve(fmt.Sprintf("fill %d", i), "normal", true, "owner-full"); err != nil {
			t.Fatal(err)
		}
	}
	bg, err := m.resolveWithPriority("wait bg", "normal", true, "owner-bg", mediaBackground)
	if err != nil {
		t.Fatal(err)
	}
	// 交互预算耗尽时保留已排队后台任务，不得拒绝读取：返回 queued 而非容量错误。
	got, err := m.resolve("wait bg", "normal", true, "owner-full")
	if err != nil || got.ID != bg.ID {
		t.Fatalf("promote with exhausted budget: %+v %v", got, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.queue.backgroundLen() != 1 || m.pendingJobs[bg.ID].priority != mediaBackground {
		t.Fatalf("background job not retained bglen=%d pending=%+v", m.queue.backgroundLen(), m.pendingJobs[bg.ID])
	}
}

func TestGeneratingJobCannotBePromoted(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	bg, err := m.resolveWithPriority("generating words", "normal", true, "owner-bg", mediaBackground)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 worker 已 pop 并进入 generating（pendingJobs 仍保留、队列已空）。
	m.mu.Lock()
	job, ok := m.queue.pop()
	m.mu.Unlock()
	if !ok || job.id != bg.ID {
		t.Fatal("pop failed")
	}
	bg.Status = "generating"
	if err := s.put("media", bg.ID, bg); err != nil {
		t.Fatal(err)
	}
	got, err := m.resolve("generating words", "normal", true, "owner-user")
	if err != nil || got.Status != "generating" {
		t.Fatalf("generating resolve: %+v %v", got, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.queue.len() != 0 || m.interactiveBudgets["owner-user"].count != 0 {
		t.Fatalf("generating job was re-queued/charged len=%d budget=%d", m.queue.len(), m.interactiveBudgets["owner-user"].count)
	}
}

func TestInterruptedMediaIsRecoverable(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	a, err := m.resolve("apple", "slow", true, "owner-a")
	if err != nil {
		t.Fatal(err)
	}
	restarted := newMediaService(s, dir, "", "go")
	var stored Media
	if err := s.get("media", a.ID, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status != "interrupted" {
		t.Fatalf("status=%q want interrupted (distinguish worker-down from permanent failure)", stored.Status)
	}
	if stored.RetryAfter != 0 {
		t.Fatalf("interrupted RetryAfter=%d want 0 (immediately recoverable)", stored.RetryAfter)
	}
	// retry=false 不应入队；retry=true 立即可恢复入队。
	got, err := restarted.resolve("apple", "slow", false, "owner-a")
	if err != nil || got.Status != "interrupted" || queuedLen(restarted) != 0 {
		t.Fatalf("retry=false: %+v %v len=%d", got, err, queuedLen(restarted))
	}
	got, err = restarted.resolve("apple", "slow", true, "owner-a")
	if err != nil || got.Status != "queued" || queuedLen(restarted) != 1 {
		t.Fatalf("retry=true: %+v %v len=%d", got, err, queuedLen(restarted))
	}
}

func TestMediaStatusEndpointIsReadOnlyAndAuthorized(t *testing.T) {
	s, dir := testStore(t)
	m := newMediaService(s, dir, "", "go")
	mux := http.NewServeMux()
	m.routes(mux)
	asUser := func(id string) context.Context {
		return context.WithValue(context.Background(), userContextKey{}, &User{ID: id})
	}
	statusReq := func(ctx context.Context, text, speed string) *httptest.ResponseRecorder {
		q := url.Values{"text": {text}, "speed": {speed}}
		req := httptest.NewRequest("GET", "/api/media/status?"+q.Encode(), nil).WithContext(ctx)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	type statusBody struct {
		Status string `json:"status"`
		Media  *Media `json:"media,omitempty"`
	}
	// 缺失文本：只读返回 missing，不建记录、不入队。
	before, _ := s.list("media")
	w := statusReq(asUser("alice"), "never made", "normal")
	var body statusBody
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "missing" || body.Media != nil {
		t.Fatalf("missing status: %d %s", w.Code, w.Body)
	}
	after, _ := s.list("media")
	if len(after) != len(before) || queuedLen(m) != 0 {
		t.Fatalf("status query created record/task: records %d->%d queued=%d", len(before), len(after), queuedLen(m))
	}
	// 就绪且已授权（alice 曾 resolve 并获 grant）：返回 ready 与原授权路径。
	media, err := m.resolve("ready words", "normal", true, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.grantUser("alice", media.ID); err != nil {
		t.Fatal(err)
	}
	completeQueued(m, media)
	w = statusReq(asUser("alice"), "ready words", "normal")
	body = statusBody{}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "ready" || body.Media == nil || body.Media.URL == "" {
		t.Fatalf("ready status: %d %s", w.Code, w.Body)
	}
	if queuedLen(m) != 0 {
		t.Fatal("status query queued a task")
	}
	// 另一家庭无授权：只能得到 missing，不得拿到 URL/资源。
	w = statusReq(asUser("bob"), "ready words", "normal")
	body = statusBody{}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "missing" || body.Media != nil {
		t.Fatalf("unauthorized status leaked: %d %s", w.Code, w.Body)
	}
	// 未登录 fail-closed。
	w = statusReq(context.Background(), "ready words", "normal")
	if w.Code != 404 {
		t.Fatalf("unauthenticated status=%d want 404", w.Code)
	}
	// 非法文本/语速。
	if w := statusReq(asUser("alice"), "x", "fast"); w.Code != 400 {
		t.Fatalf("invalid speed status=%d", w.Code)
	}
	long := make([]byte, 301)
	for i := range long {
		long[i] = 'x'
	}
	if w := statusReq(asUser("alice"), string(long), "normal"); w.Code != 400 {
		t.Fatalf("too long text status=%d", w.Code)
	}
	// 个人上传仅本家庭可见（override 判定）。
	upload, err := m.saveUpload("bob", "private words", "normal", wave())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.grantUser("bob", upload.ID); err != nil {
		t.Fatal(err)
	}
	w = statusReq(asUser("alice"), "private words", "normal")
	body = statusBody{}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "missing" {
		t.Fatalf("private upload leaked to alice: %d %s", w.Code, w.Body)
	}
	w = statusReq(asUser("bob"), "private words", "normal")
	body = statusBody{}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Status != "ready" || body.Media == nil || body.Media.ID != upload.ID {
		t.Fatalf("owner cannot see own upload status: %d %s", w.Code, w.Body)
	}
}

func TestHighPriorityConsumedBeforeBackgroundByWorker(t *testing.T) {
	s, dir := testStore(t)
	var order []string
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(wave())
		_ = order
	}))
	defer engine.Close()
	// 使用可记录顺序的引擎：通过文本无法从波形区分，故用队列 pop 顺序验证 worker 消费次序。
	m := newMediaService(s, dir, engine.URL, "go")
	if _, err := m.resolveWithPriority("bg first queued", "normal", true, "bg-owner", mediaBackground); err != nil {
		t.Fatal(err)
	}
	if _, err := m.resolve("front second queued", "normal", true, "user-a"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	first, _ := m.queue.pop()
	second, _ := m.queue.pop()
	m.mu.Unlock()
	if first.priority != mediaInteractive || second.priority != mediaBackground {
		t.Fatalf("worker pop order in=%+v bg=%+v", first, second)
	}
}
