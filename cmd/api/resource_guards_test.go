package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLegacyAudioProxyEndpointsRemoved 验证旧音频代理端点已下线：
// 未登录不可达（401）、学生模式不可达（403）、家长登录后 404 且不回退 HTML。
func TestLegacyAudioProxyEndpointsRemoved(t *testing.T) {
	// 学生白名单不再放行旧端点。
	for _, path := range []string{"/api/pronunciation?word=apple", "/api/audio?file=apple.ogg"} {
		r := httptest.NewRequest("GET", path, nil)
		if studentModeAllowed(r) {
			t.Fatalf("studentModeAllowed(%s) = true, want false", path)
		}
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(filepath.Join(dir, "wordy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	auth := newAuth(db)
	mux := http.NewServeMux()
	privateMux := http.NewServeMux()
	auth.routes(mux)
	auth.learnerRoutes(privateMux)
	// 与生产接线一致：/api/ 走鉴权，根路径回退前端；旧端点不再注册到 privateMux。
	mux.Handle("/api/", auth.require(privateMux))
	frontendDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(frontendDir, "index.html"), []byte("frontend-index-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	mux.Handle("/", frontendHandler(frontendDir))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	jar, _ := cookiejar.New(nil)
	anon := &http.Client{Jar: jar}
	for _, path := range []string{"/api/pronunciation?word=apple", "/api/audio?file=apple.ogg"} {
		res, err := anon.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("anonymous %s: got %d %s, want 401", path, res.StatusCode, body)
		}
		if strings.Contains(string(body), "frontend-index-marker") {
			t.Fatalf("anonymous %s fell back to frontend HTML", path)
		}
	}

	family, _ := registerFamily(t, server, auth, "guard_family", "Pass123456!", "守护家庭")
	// 家长模式：404 且不是 HTML 回退。
	for _, path := range []string{"/api/pronunciation?word=apple", "/api/audio?file=apple.ogg"} {
		res, err := family.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 404 {
			t.Fatalf("parent %s: got %d %s, want 404", path, res.StatusCode, body)
		}
		if strings.Contains(string(body), "frontend-index-marker") || strings.Contains(res.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("parent %s fell back to HTML: %d %s", path, res.StatusCode, body)
		}
	}

	// 切换到学生模式后仍不可达（403）。
	res := mustDoJSON(t, family, "GET", server.URL+"/api/learners", nil)
	var learnersResp struct {
		ActiveLearnerID string `json:"activeLearnerId"`
	}
	if err := json.NewDecoder(res.Body).Decode(&learnersResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res = mustDoJSON(t, family, "POST", server.URL+"/api/session/learner", map[string]string{
		"learnerId": learnersResp.ActiveLearnerID, "mode": "student",
	})
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("switch to student mode: %d", res.StatusCode)
	}
	for _, path := range []string{"/api/pronunciation?word=apple", "/api/audio?file=apple.ogg"} {
		res, err := family.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("student %s: got %d %s, want 403", path, res.StatusCode, body)
		}
		if strings.Contains(string(body), "frontend-index-marker") {
			t.Fatalf("student %s fell back to frontend HTML", path)
		}
	}
}

// TestFrontendHandlerAPIPathNotHTML 验证前端处理器对 /api/ 路径不返回 HTML。
func TestFrontendHandlerAPIPathNotHTML(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("frontend-index-marker"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := frontendHandler(dir)
	for _, path := range []string{"/api/pronunciation?word=apple", "/api/audio?file=apple.ogg", "/api/unknown"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 || strings.Contains(w.Body.String(), "frontend-index-marker") {
			t.Fatalf("%s: got %d %q, want 404 without HTML", path, w.Code, w.Body.String())
		}
	}
}

// TestMediaAccessFailsClosedWithoutOwner 验证无 owner（未登录且非管理员）媒体访问被拒，
// 无用户媒体列表不返回全部媒体；普通用户列表行为保持按授权返回。
func TestMediaAccessFailsClosedWithoutOwner(t *testing.T) {
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	saved, err := service.saveAudio(Media{ID: "guard-media-1", Text: "guarded", Speed: "normal", Voice: "Heart", Source: "kokoro-go"}, wave())
	if err != nil {
		t.Fatal(err)
	}
	if err := service.grantUser("owner-1", saved.ID); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	service.routes(mux)

	// 无上下文请求：access 必须拒绝。
	if service.access(httptest.NewRequest("GET", "/api/media/"+saved.ID, nil), saved.ID) {
		t.Fatal("access() allowed request without owner")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", saved.URL, nil))
	if w.Code != 404 {
		t.Fatalf("no-owner file access: got %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/media/"+saved.ID, nil))
	if w.Code != 404 {
		t.Fatalf("no-owner metadata access: got %d, want 404", w.Code)
	}

	// 无用户列表：返回空列表，不得返回全部媒体。
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/media", nil))
	if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte(saved.ID)) {
		t.Fatalf("no-owner media list leaked: %d %s", w.Code, w.Body.String())
	}

	// 普通用户（已授权）：列表与文件行为不变。
	withUser := func(r *http.Request) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), userContextKey{}, &User{ID: "owner-1"}))
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, withUser(httptest.NewRequest("GET", "/api/media", nil)))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(saved.ID)) {
		t.Fatalf("owner media list: got %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, withUser(httptest.NewRequest("GET", saved.URL, nil)))
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), wave()) {
		t.Fatalf("owner file access: got %d", w.Code)
	}
	// 未授权的普通用户仍被拒。
	other := httptest.NewRequest("GET", saved.URL, nil).WithContext(
		context.WithValue(context.Background(), userContextKey{}, &User{ID: "stranger"}))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, other)
	if w.Code != 404 {
		t.Fatalf("stranger file access: got %d, want 404", w.Code)
	}
}

// TestBoundedWindowIsolationExpiryAndNoEviction 验证有界桶：满桶拒绝新键、
// 不驱逐已有失败计数、过期后恢复。
func TestBoundedWindowIsolationExpiryAndNoEviction(t *testing.T) {
	now := time.Now()
	bucket := newBoundedWindow(2)
	// victim 达到上限（2 次放行，第 3 次拒绝）。
	if bucket.limitedAt("victim", 2, 10*time.Minute, now) || bucket.limitedAt("victim", 2, 10*time.Minute, now) {
		t.Fatal("first two attempts should pass")
	}
	if !bucket.limitedAt("victim", 2, 10*time.Minute, now) {
		t.Fatal("third attempt should be limited")
	}
	// 填满桶：再加入一个不同键。
	if bucket.limitedAt("other", 2, 10*time.Minute, now) {
		t.Fatal("second distinct key should pass while bucket has room")
	}
	if bucket.size() != 2 {
		t.Fatalf("bucket size = %d, want 2", bucket.size())
	}
	// 桶满后新键被拒，且不驱逐 victim 的失败计数（victim 仍被限流）。
	for i := 0; i < 5; i++ {
		if !bucket.limitedAt("attacker-"+fmt.Sprint(i), 2, 10*time.Minute, now) {
			t.Fatalf("new key %d should be rejected when bucket full", i)
		}
	}
	if !bucket.limitedAt("victim", 2, 10*time.Minute, now) {
		t.Fatal("victim failure count was evicted/reset by bucket pressure")
	}
	if bucket.size() != 2 {
		t.Fatalf("bucket size = %d after pressure, want 2", bucket.size())
	}
	// 窗口过期后恢复：victim 与新键均可再次通过。
	later := now.Add(11 * time.Minute)
	if bucket.limitedAt("victim", 2, 10*time.Minute, later) {
		t.Fatal("victim should recover after window expiry")
	}
	if bucket.limitedAt("newcomer", 2, 10*time.Minute, later) {
		t.Fatal("new key should pass after expired entries are swept")
	}
	// 不同类别的桶互不影响。
	adminBucket := newBoundedWindow(2)
	if adminBucket.limitedAt("attacker-9", 2, 10*time.Minute, now) {
		t.Fatal("admin bucket should not be affected by public bucket pressure")
	}
}

// TestAuthBucketsPublicFullAdminStillAvailable 验证公共登录桶填满后管理员桶仍可用。
func TestAuthBucketsPublicFullAdminStillAvailable(t *testing.T) {
	s, _ := testStore(t)
	a := newAuth(s)
	// 测试中缩小容量以模拟“公共桶被填满”。
	a.publicLoginLimits = newBoundedWindow(2)
	a.adminLoginLimits = newBoundedWindow(2)
	reqFrom := func(ip string) *http.Request {
		r := httptest.NewRequest("POST", "/api/auth/login", nil)
		r.RemoteAddr = ip + ":1234"
		return r
	}
	if a.loginLimited(reqFrom("10.0.0.1")) || a.loginLimited(reqFrom("10.0.0.2")) {
		t.Fatal("first two public peers should pass")
	}
	if !a.loginLimited(reqFrom("10.0.0.3")) {
		t.Fatal("third public peer should be rejected when public bucket is full")
	}
	if a.adminLoginLimited(reqFrom("10.0.0.3")) {
		t.Fatal("admin bucket should still accept when public bucket is full")
	}
}

// TestCaptchaPoolsPartitionedAndPerBindingBound 验证公共/管理员验证码池分区、
// 满池不影响另一池、同绑定仅保留最近 3 个挑战。
func TestCaptchaPoolsPartitionedAndPerBindingBound(t *testing.T) {
	now := time.Now()
	pub := newChallenges()
	pub.capacity = 2
	adm := newChallengesWithCapacity(2)

	id1, ok1 := pub.issue(captchaBinding("login", "10.0.0.1"), "11111", now, captchaLifetime, 1)
	_, ok2 := pub.issue(captchaBinding("login", "10.0.0.2"), "22222", now, captchaLifetime, 1)
	if !ok1 || !ok2 {
		t.Fatal("public pool should issue up to capacity")
	}
	if _, ok := pub.issue(captchaBinding("login", "10.0.0.3"), "33333", now, captchaLifetime, 1); ok {
		t.Fatal("full public pool should reject new challenge")
	}
	adminID, ok := adm.issue(captchaBinding("admin_login", "10.0.0.3"), "99999", now, captchaLifetime, 1)
	if !ok {
		t.Fatal("admin pool should still issue when public pool is full")
	}
	if pub.verify(adminID, captchaBinding("admin_login", "10.0.0.3"), "99999", now) {
		t.Fatal("admin challenge must not verify in public pool")
	}
	if !adm.verify(adminID, captchaBinding("admin_login", "10.0.0.3"), "99999", now) {
		t.Fatal("admin challenge should verify in admin pool")
	}
	if adm.verify(adminID, captchaBinding("admin_login", "10.0.0.3"), "99999", now) {
		t.Fatal("challenge must be single-use")
	}
	// 公共池原有挑战未被管理员流量影响。
	if !pub.verify(id1, captchaBinding("login", "10.0.0.1"), "11111", now) {
		t.Fatal("existing public challenge should survive admin pool traffic")
	}

	// 同绑定上限：4 次签发只保留最近 3 个，最旧的失效但不影响其它绑定。
	pool := newChallenges()
	binding := captchaBinding("register", "10.9.9.9")
	var ids []string
	for i, code := range []string{"11111", "22222", "33333", "44444"} {
		id, ok := pool.issue(binding, code, now, captchaLifetime, 1)
		if !ok {
			t.Fatalf("issue %d failed", i)
		}
		ids = append(ids, id)
	}
	if pool.verify(ids[0], binding, "11111", now) {
		t.Fatal("oldest challenge for same binding should have been replaced")
	}
	for i, code := range []string{"22222", "33333", "44444"} {
		if !pool.verify(ids[i+1], binding, code, now) {
			t.Fatalf("challenge %d should still verify", i+1)
		}
	}
}

// TestRandFailureFailsClosed 验证随机源失败时验证码池不以零值密钥签发、
// 邮件密钥生成与 nonce 生成显式向上传递错误且不panic、不落零值密钥文件。
func TestRandFailureFailsClosed(t *testing.T) {
	original := secureRandRead
	secureRandRead = func(b []byte) (int, error) { return 0, errors.New("rand unavailable") }
	defer func() { secureRandRead = original }()

	pool := newChallenges()
	if pool.keyErr == nil {
		t.Fatal("pool should record rand failure")
	}
	if _, ok := pool.issue("binding", "12345", time.Now(), time.Minute, 1); ok {
		t.Fatal("issue must fail closed when rand fails")
	}

	dir := t.TempDir()
	svc := &mailService{keyPath: filepath.Join(dir, "mail.key")}
	if _, err := svc.encryption(true); err == nil {
		t.Fatal("encryption must return error when rand fails")
	}
	if _, err := os.Stat(svc.keyPath); !os.IsNotExist(err) {
		t.Fatalf("zero-value key file must not be written, stat err=%v", err)
	}
	if err := os.WriteFile(svc.keyPath, bytes.Repeat([]byte{7}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.seal("smtp-secret"); err == nil {
		t.Fatal("seal must return error when nonce rand fails")
	}
}

// TestMediaStatusWriteFailureIsLogged 验证媒体状态落库失败至少记日志，
// 且 resolve 成功路径返回值语义不变（返回 failed 媒体而非错误）。
func TestMediaStatusWriteFailureIsLogged(t *testing.T) {
	s, dir := testStore(t)
	service := newMediaService(s, dir, "", "go")
	saved, err := service.saveAudio(Media{ID: service.id("logged apple", "normal"), Text: "logged apple", Speed: "normal", Voice: "Heart", Source: "kokoro-go"}, wave())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(service.filename(saved)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec(`CREATE TRIGGER fail_guard_media BEFORE UPDATE ON media BEGIN SELECT RAISE(ABORT,'guard test failure'); END`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() { log.SetOutput(os.Stderr); log.SetFlags(oldFlags) }()

	result, err := service.resolve("logged apple", "normal", false, "owner-1")
	log.SetOutput(os.Stderr)
	log.SetFlags(oldFlags)
	if err != nil {
		t.Fatalf("resolve should keep success-path semantics, got err %v", err)
	}
	if result.Status != "failed" {
		t.Fatalf("resolve result status = %q, want failed", result.Status)
	}
	if !strings.Contains(buf.String(), saved.ID) {
		t.Fatalf("status write failure was not logged, log=%q", buf.String())
	}
}

// TestMailCompletionFailureIsLogged 验证邮件发送记录完成落库失败记日志，
// 且发送成功路径返回值不变（仍返回 nil）。
func TestMailCompletionFailureIsLogged(t *testing.T) {
	db, admin, _ := accountServer(t)
	loginPlatformAdmin(t, db, admin, "guard_mail_admin")
	if status, body, _ := admin.request("POST", "/api/admin/mail/settings", map[string]any{
		"host": "smtp.example.test", "port": 465, "tls": "tls",
		"username": "noreply@example.test", "from": "noreply@example.test",
		"password": "smtp-secret-password",
	}); status != 200 {
		t.Fatalf("save SMTP settings: %d %s", status, body)
	}
	admin.mail.deliverReset = func(context.Context, smtpConfig, string, string, string) error { return nil }
	if _, err := db.Exec(`CREATE TRIGGER fail_guard_mail BEFORE UPDATE ON mail_send_records BEGIN SELECT RAISE(ABORT,'guard test failure'); END`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	err := admin.mail.sendPasswordResetForUser(context.Background(), mailActor{
		Type: mailActorFamilyUser, ID: "u-guard", Username: "guard_user", DisplayName: "守卫用户",
	}, "guard@example.test", "123456")
	log.SetOutput(os.Stderr)
	log.SetFlags(oldFlags)
	if err != nil {
		t.Fatalf("send should keep success-path semantics, got %v", err)
	}
	if !strings.Contains(buf.String(), "完成邮件发送记录") {
		t.Fatalf("mail completion failure was not logged, log=%q", buf.String())
	}
}
