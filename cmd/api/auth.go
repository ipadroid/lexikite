package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

type User struct {
	ID              string `json:"id"`
	Username        string `json:"username"`
	DisplayName     string `json:"displayName"`
	Email           string `json:"email,omitempty"`
	Phone           string `json:"phone,omitempty"`
	Role            string `json:"role"`
	SessionMode     string `json:"sessionMode,omitempty"`
	ActiveLearnerID string `json:"activeLearnerId,omitempty"`
}
type PlatformAdmin struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}
type userContextKey struct{}
type adminContextKey struct{}

func currentUser(r *http.Request) *User {
	u, _ := r.Context().Value(userContextKey{}).(*User)
	return u
}
func currentAdmin(r *http.Request) *PlatformAdmin {
	a, _ := r.Context().Value(adminContextKey{}).(*PlatformAdmin)
	return a
}
func randomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func (s *store) scope(owner string) *store {
	if s.root != nil {
		return s.root.scope(owner)
	}
	// 子实例继承写池与读池（同一 root 所有），不各自新建连接。
	return &store{DB: s.DB, readDB: s.readDB, owner: owner, root: s}
}
func (s *store) forRequest(r *http.Request) *store {
	if s.owner != "" {
		return s
	}
	if u := currentUser(r); u != nil {
		return s.scope(u.ID)
	}
	return s
}
func (s *store) initAccounts() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS users(id TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE,display_name TEXT NOT NULL,password_hash BLOB NOT NULL,role TEXT NOT NULL,created_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS platform_admins(id TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE,display_name TEXT NOT NULL,password_hash BLOB NOT NULL,created_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS admin_sessions(hash TEXT PRIMARY KEY,admin_id TEXT NOT NULL,expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS import_requests(owner TEXT NOT NULL,request_id TEXT NOT NULL,digest TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(owner,request_id));
 CREATE TABLE IF NOT EXISTS sessions(hash TEXT PRIMARY KEY,user_id TEXT NOT NULL,expires INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS sessions_user_id ON sessions(user_id);
 CREATE TABLE IF NOT EXISTS disabled_family_users(user_id TEXT PRIMARY KEY REFERENCES users(id));
 CREATE TABLE IF NOT EXISTS user_records(owner TEXT NOT NULL,kind TEXT NOT NULL,id TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(owner,kind,id));
 CREATE TABLE IF NOT EXISTS app_settings(key TEXT PRIMARY KEY,value TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS copy_requests(owner TEXT NOT NULL,request_id TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(owner,request_id));
 CREATE TABLE IF NOT EXISTS media_access(user_id TEXT NOT NULL,media_id TEXT NOT NULL,PRIMARY KEY(user_id,media_id));`)
	if err != nil {
		return err
	}
	if _, err := s.Exec(`CREATE INDEX IF NOT EXISTS media_access_resource ON media_access(media_id);
 CREATE TABLE IF NOT EXISTS media_aliases(id TEXT PRIMARY KEY,media_id TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS media_overrides(user_id TEXT NOT NULL,text TEXT NOT NULL,speed TEXT NOT NULL,media_id TEXT NOT NULL,PRIMARY KEY(user_id,text,speed));
 CREATE TABLE IF NOT EXISTS media_file_gc(filename TEXT PRIMARY KEY);
 CREATE TABLE IF NOT EXISTS media_transcodes(media_id TEXT NOT NULL, wav_sha256 TEXT NOT NULL, state TEXT NOT NULL,
   due INTEGER NOT NULL, PRIMARY KEY(media_id,wav_sha256));
 CREATE INDEX IF NOT EXISTS media_transcodes_due ON media_transcodes(due);`); err != nil {
		return err
	}
	if _, err := s.Exec(`CREATE TABLE IF NOT EXISTS practice_papers(id TEXT PRIMARY KEY,author_id TEXT NOT NULL,body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS practice_runs(id TEXT PRIMARY KEY,paper_id TEXT NOT NULL,learner_id TEXT NOT NULL,
   positions TEXT NOT NULL,retry_of TEXT NOT NULL DEFAULT '',updated_at TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS practice_runs_learner ON practice_runs(learner_id,updated_at DESC,id);
 CREATE TABLE IF NOT EXISTS practice_responses(run_id TEXT NOT NULL,position INTEGER NOT NULL,body TEXT NOT NULL,
   PRIMARY KEY(run_id,position));`); err != nil {
		return err
	}
	if _, err := s.Exec(`CREATE TABLE IF NOT EXISTS sync_revisions(owner TEXT PRIMARY KEY,revision INTEGER NOT NULL);
 CREATE TRIGGER IF NOT EXISTS sync_record_insert AFTER INSERT ON user_records BEGIN
   UPDATE sync_revisions SET revision=revision+1 WHERE owner=NEW.owner;
   INSERT INTO sync_revisions SELECT NEW.owner,1 WHERE NOT EXISTS (SELECT 1 FROM sync_revisions WHERE owner=NEW.owner);
 END;
 CREATE TRIGGER IF NOT EXISTS sync_record_update AFTER UPDATE OF body ON user_records WHEN OLD.body != NEW.body BEGIN
   UPDATE sync_revisions SET revision=revision+1 WHERE owner=NEW.owner;
   INSERT INTO sync_revisions SELECT NEW.owner,1 WHERE NOT EXISTS (SELECT 1 FROM sync_revisions WHERE owner=NEW.owner);
 END;
 CREATE TRIGGER IF NOT EXISTS sync_record_delete AFTER DELETE ON user_records BEGIN
   UPDATE sync_revisions SET revision=revision+1 WHERE owner=OLD.owner;
   INSERT INTO sync_revisions SELECT OLD.owner,1 WHERE NOT EXISTS (SELECT 1 FROM sync_revisions WHERE owner=OLD.owner);
 END;`); err != nil {
		return err
	}
	if err := s.ensureUserColumn("email", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureUserColumn("phone", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if _, err := s.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS users_email_unique ON users(lower(email)) WHERE email != ''`); err != nil {
		return err
	}
	if err := s.initReview(); err != nil {
		return err
	}
	if err := s.initLearners(); err != nil {
		return err
	}
	if err := s.initDailySettings(); err != nil {
		return err
	}
	if err := s.initCardFavorites(); err != nil {
		return err
	}
	if err := s.initAssignments(); err != nil {
		return err
	}
	if err := s.initMailSendRecords(); err != nil {
		return err
	}
	if err := s.initAuditLogs(); err != nil {
		return err
	}
	var seeded string
	if s.QueryRow("SELECT value FROM app_settings WHERE key='public_seeded_v1'").Scan(&seeded) == nil {
		return nil
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	c := Collection{ID: "system-starter", Name: "系统入门英语", Description: "常见单词与生活例句，复制后即可独立学习和修改。", Published: true}
	body, _ := json.Marshal(c)
	if _, err = tx.Exec("INSERT OR IGNORE INTO user_records(owner,kind,id,body) VALUES('@public','collections',?,?)", c.ID, string(body)); err != nil {
		return err
	}
	for _, card := range seedCards {
		card.ID = "starter-" + card.ID
		card.CollectionID = c.ID
		body, _ = json.Marshal(card)
		if _, err = tx.Exec("INSERT OR IGNORE INTO user_records(owner,kind,id,body) VALUES('@public','cards',?,?)", card.ID, string(body)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO app_settings(key,value) VALUES('public_seeded_v1','1')"); err != nil {
		return err
	}
	return tx.Commit()
}

type authService struct {
	store           *store
	dummy           []byte
	cookieName      string
	adminCookieName string
	// captchas 为公共验证码池，adminCaptchas 为管理员专用池，两者不互通。
	captchas      *challenges
	adminCaptchas *challenges
	mail          *mailService
	// 限流按固定类别分桶（服务初始化时创建，不按请求路径动态建桶）：
	// 某桶容量满仅拒绝该类别的新键，不影响其它类别，也不驱逐已有失败计数。
	publicLoginLimits   *boundedWindow
	adminLoginLimits    *boundedWindow
	registerLimits      *boundedWindow
	resetLimits         *boundedWindow
	publicCaptchaLimits *boundedWindow
	adminCaptchaLimits  *boundedWindow
	otherLimits         *boundedWindow
}

// 各限流桶的容量（最大不同键数）按类别风险与预期规模取值；
// 管理员侧键数天然很少，给小容量即可避免公共流量将其挤占。
const (
	publicLoginBucketCapacity   = 4096
	adminLoginBucketCapacity    = 512
	registerBucketCapacity      = 1024
	resetBucketCapacity         = 1024
	publicCaptchaBucketCapacity = 2048
	adminCaptchaBucketCapacity  = 512
	otherBucketCapacity         = 2048
)

func newAuth(s *store) *authService {
	dummy, _ := bcrypt.GenerateFromPassword([]byte(randomID()), 12)
	name := os.Getenv("WORDY_SESSION_COOKIE")
	if name == "" {
		name = "wordy_session"
	}
	adminName := os.Getenv("WORDY_ADMIN_SESSION_COOKIE")
	if adminName == "" {
		adminName = "wordy_admin_session"
	}
	return &authService{
		store: s, dummy: dummy, cookieName: name, adminCookieName: adminName,
		captchas:            newChallenges(),
		adminCaptchas:       newChallengesWithCapacity(adminChallengeCapacity),
		publicLoginLimits:   newBoundedWindow(publicLoginBucketCapacity),
		adminLoginLimits:    newBoundedWindow(adminLoginBucketCapacity),
		registerLimits:      newBoundedWindow(registerBucketCapacity),
		resetLimits:         newBoundedWindow(resetBucketCapacity),
		publicCaptchaLimits: newBoundedWindow(publicCaptchaBucketCapacity),
		adminCaptchaLimits:  newBoundedWindow(adminCaptchaBucketCapacity),
		otherLimits:         newBoundedWindow(otherBucketCapacity),
	}
}

// captchaPool 按用途选择验证码池：管理员登录走管理员池，其余走公共池。
func (a *authService) captchaPool(purpose string) *challenges {
	if purpose == "admin_login" {
		return a.adminCaptchas
	}
	return a.captchas
}

func (a *authService) loginLimited(r *http.Request) bool {
	return a.publicLoginLimits.limited(requestPeer(r), 20, 10*time.Minute)
}
func (a *authService) adminLoginLimited(r *http.Request) bool {
	return a.adminLoginLimits.limited(requestPeer(r), 20, 10*time.Minute)
}
func (a *authService) registerLimited(r *http.Request) bool {
	return a.registerLimits.limited(requestPeer(r), 20, 10*time.Minute)
}

// resetLimited 是密码重置（发送/提交）的出口限流，operation 只取固定字面量。
func (a *authService) resetLimited(r *http.Request, operation string) bool {
	return a.resetLimits.limited(requestPeer(r)+":"+operation, 20, 10*time.Minute)
}
func (a *authService) unlockLimited(r *http.Request) bool {
	return a.otherLimits.limited("unlock:"+requestPeer(r), 20, 10*time.Minute)
}
func (a *authService) captchaIssueLimited(r *http.Request, purpose string) bool {
	if purpose == "admin_login" {
		return a.adminCaptchaLimits.limited(requestPeer(r), 60, 10*time.Minute)
	}
	return a.publicCaptchaLimits.limited(requestPeer(r), 60, 10*time.Minute)
}
func (a *authService) otherLimited(key string, limit int, duration time.Duration) bool {
	return a.otherLimits.limited(key, limit, duration)
}
func (a *authService) resetBucketLimited(key string, limit int, duration time.Duration) bool {
	return a.resetLimits.limited(key, limit, duration)
}

// hashedRateKey 对邮箱等规范化标识作单向哈希后再用作计数键，避免明文落入内存键并便于安全日志引用。
func hashedRateKey(prefix, value string) string {
	sum := sha256.Sum256([]byte(value))
	return prefix + ":" + hex.EncodeToString(sum[:])
}
func (a *authService) user(r *http.Request) (User, error) {
	var u User
	c, err := r.Cookie(a.cookieName)
	if err != nil || len(c.Value) > 100 {
		return u, errors.New("no session")
	}
	// 鉴权会话 SELECT 为每请求必经纯读，迁移读池；其后的 resolveActiveLearner
	// 可能补建默认档案，仍走写池（该写在 resolveActiveLearner 内且先于业务处理完成）。
	err = a.store.reader().QueryRowContext(r.Context(), `SELECT u.id,u.username,u.display_name,u.email,u.phone,u.role,s.mode,s.active_learner_id
		FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.hash=? AND s.expires>? AND NOT EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=u.id)`,
		tokenHash(c.Value), time.Now().Unix()).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Phone, &u.Role, &u.SessionMode, &u.ActiveLearnerID)
	if err != nil {
		return u, err
	}
	u.SessionMode = normalizeSessionMode(u.SessionMode)
	if active, err := a.store.resolveActiveLearner(&u); err == nil {
		u.ActiveLearnerID = active.ID
	}
	return u, nil
}
func (a *authService) adminUser(r *http.Request) (PlatformAdmin, error) {
	var admin PlatformAdmin
	c, err := r.Cookie(a.adminCookieName)
	if err != nil || len(c.Value) > 100 {
		return admin, errors.New("no admin session")
	}
	err = a.store.reader().QueryRowContext(r.Context(), "SELECT p.id,p.username,p.display_name FROM admin_sessions s JOIN platform_admins p ON p.id=s.admin_id WHERE s.hash=? AND s.expires>?", tokenHash(c.Value), time.Now().Unix()).Scan(&admin.ID, &admin.Username, &admin.DisplayName)
	if err == nil {
		admin.Role = "platform_admin"
	}
	return admin, err
}
func (a *authService) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/admin/") {
			http.Error(w, "需要平台管理员权限", 403)
			return
		}
		u, err := a.user(r)
		if err != nil {
			http.Error(w, "请先登录", 401)
			return
		}
		if expected := r.Header.Get("X-Wordy-Account"); expected != "" && expected != u.ID {
			http.Error(w, "账号已切换，请重新登录", 401)
			return
		}
		if u.SessionMode == sessionModeStudent && !studentModeAllowed(r) {
			http.Error(w, "当前为学习模式，仅家长模式可执行管理操作", 403)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userContextKey{}, &u)))
	})
}
func (a *authService) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		admin, err := a.adminUser(r)
		if err != nil {
			if _, userErr := a.user(r); userErr == nil {
				http.Error(w, "需要平台管理员权限", 403)
				return
			}
			http.Error(w, "请先登录平台管理后台", 401)
			return
		}
		if expected := r.Header.Get("X-Wordy-Account"); expected != "" && expected != admin.ID {
			http.Error(w, "管理员账号已切换，请重新登录", 401)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminContextKey{}, &admin)))
	})
}

var errFamilyUserDisabled = errors.New("此家庭账号已停用，请联系平台管理员")

const (
	sessionLifetimeDefault  = 24 * time.Hour
	sessionLifetimeRemember = 30 * 24 * time.Hour
)

func (a *authService) session(w http.ResponseWriter, r *http.Request, u User, rememberMe bool) error {
	token := randomID()
	lifetime := sessionLifetimeDefault
	if rememberMe {
		lifetime = sessionLifetimeRemember
	}
	expires := time.Now().Add(lifetime)
	activeLearnerID := ""
	if learner, err := a.store.ensureDefaultLearner(u.ID, u.DisplayName); err == nil {
		activeLearnerID = learner.ID
	}
	// Check status in the insert so a concurrent suspension cannot miss a new session.
	result, err := a.store.Exec(`INSERT INTO sessions(hash,user_id,expires,mode,active_learner_id)
		SELECT ?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=?)`,
		tokenHash(token), u.ID, expires.Unix(), sessionModeParent, activeLearnerID, u.ID)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return errFamilyUserDisabled
	}
	if old, err := r.Cookie(a.cookieName); err == nil {
		_, _ = a.store.Exec("DELETE FROM sessions WHERE hash=?", tokenHash(old.Value))
	}
	_, _ = a.store.Exec("DELETE FROM sessions WHERE expires<=?", time.Now().Unix())
	cookie := &http.Cookie{
		Name:     a.cookieName,
		Value:    token,
		Path:     "/api",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || os.Getenv("WORDY_COOKIE_SECURE") == "true",
	}
	// 仅勾选“记住我”时写入持久化过期时间，否则作为浏览器会话 Cookie（关闭浏览器即失效）。
	if rememberMe {
		cookie.MaxAge = int(lifetime.Seconds())
		cookie.Expires = expires
	}
	http.SetCookie(w, cookie)
	return nil
}
func (a *authService) adminSession(w http.ResponseWriter, r *http.Request, admin PlatformAdmin) error {
	token := randomID()
	expires := time.Now().Add(7 * 24 * time.Hour)
	if _, err := a.store.Exec("INSERT INTO admin_sessions(hash,admin_id,expires) VALUES(?,?,?)", tokenHash(token), admin.ID, expires.Unix()); err != nil {
		return err
	}
	if old, err := r.Cookie(a.adminCookieName); err == nil {
		_, _ = a.store.Exec("DELETE FROM admin_sessions WHERE hash=?", tokenHash(old.Value))
	}
	_, _ = a.store.Exec("DELETE FROM admin_sessions WHERE expires<=?", time.Now().Unix())
	http.SetCookie(w, &http.Cookie{Name: a.adminCookieName, Value: token, Path: "/api/admin", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || os.Getenv("WORDY_COOKIE_SECURE") == "true", MaxAge: 7 * 24 * 3600, Expires: expires})
	return nil
}

var (
	usernamePattern = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)
	phonePattern    = regexp.MustCompile(`^1[3-9]\d{9}$`)
)

// validatePassword 校验密码需为 8–16 位可见 ASCII 字符，且同时包含字母、数字和特殊字符。
func validatePassword(password string) error {
	if len(password) < 8 || len(password) > 16 {
		return errors.New("密码需为8–16位，且同时包含字母、数字和特殊字符")
	}
	var hasLetter, hasDigit, hasSpecial bool
	for _, ch := range password {
		if ch < 33 || ch > 126 {
			return errors.New("密码仅支持8–16位可见字母、数字和常用特殊字符，不能包含空格")
		}
		switch {
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z'):
			hasLetter = true
		case ch >= '0' && ch <= '9':
			hasDigit = true
		default:
			hasSpecial = true
		}
	}
	if !hasLetter || !hasDigit || !hasSpecial {
		return errors.New("密码需为8–16位，且同时包含字母、数字和特殊字符")
	}
	return nil
}

// normalizePhone 校验可选手机号，留空时允许通过，非空时需为 11 位中国大陆手机号。
func normalizePhone(raw string) (string, bool) {
	phone := strings.TrimSpace(raw)
	if phone == "" {
		return "", true
	}
	return phone, phonePattern.MatchString(phone)
}

func (s *store) ensureUserColumn(name, definition string) error {
	rows, err := s.Query("PRAGMA table_info(users)")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if colName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.Exec("ALTER TABLE users ADD COLUMN " + name + " " + definition)
	return err
}

func (a *authService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/captcha", a.issueCaptcha)
	mux.HandleFunc("GET /api/auth/me", func(w http.ResponseWriter, r *http.Request) {
		u, err := a.user(r)
		if err != nil {
			http.Error(w, "请先登录", 401)
			return
		}
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("GET /api/auth/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"registrationOpen": true})
	})
	mux.HandleFunc("POST /api/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if a.registerLimited(r) {
			http.Error(w, "尝试过于频繁，请稍后再试", 429)
			return
		}
		var input struct {
			captchaInput
			Username, Password, DisplayName, Email, Phone string
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "注册信息无效", 400)
			return
		}
		if !a.checkCaptcha(w, r, "register", input.captchaInput) {
			return
		}
		input.Username = strings.ToLower(strings.TrimSpace(input.Username))
		input.DisplayName = strings.TrimSpace(input.DisplayName)
		if !usernamePattern.MatchString(input.Username) || utf8.RuneCountInString(input.DisplayName) > 60 {
			http.Error(w, "用户名需3–32位字母、数字、下划线或短横线，昵称不超过60个字符", 400)
			return
		}
		email, validEmail := emailAddress(input.Email)
		if !validEmail {
			http.Error(w, "请填写有效的邮箱地址（用于找回密码等安全通知）", 400)
			return
		}
		email = strings.ToLower(email)
		phone, validPhone := normalizePhone(input.Phone)
		if !validPhone {
			http.Error(w, "手机号格式不正确，请填写11位手机号或留空", 400)
			return
		}
		if err := validatePassword(input.Password); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if input.DisplayName == "" {
			input.DisplayName = input.Username
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), 12)
		if err != nil {
			http.Error(w, "无法处理密码", 500)
			return
		}
		a.store.writerMutex().Lock()
		defer a.store.writerMutex().Unlock()
		tx, err := a.store.Begin()
		if err != nil {
			http.Error(w, "注册失败", 500)
			return
		}
		defer tx.Rollback()
		u := User{ID: randomID(), Username: input.Username, DisplayName: input.DisplayName, Email: email, Phone: phone, Role: "user"}
		var exists string
		if tx.QueryRow("SELECT id FROM users WHERE username=?", u.Username).Scan(&exists) == nil {
			http.Error(w, "用户名已存在", 409)
			return
		}
		if tx.QueryRow("SELECT id FROM users WHERE lower(email)=?", u.Email).Scan(&exists) == nil {
			http.Error(w, "该邮箱已被注册", 409)
			return
		}
		if _, err = tx.Exec("INSERT INTO users(id,username,display_name,email,phone,password_hash,role,created_at) VALUES(?,?,?,?,?,?,?,?)", u.ID, u.Username, u.DisplayName, u.Email, u.Phone, hash, u.Role, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			http.Error(w, "注册失败", 500)
			return
		}
		if err = tx.Commit(); err != nil {
			http.Error(w, "注册失败", 500)
			return
		}
		if err := a.session(w, r, u, false); errors.Is(err, errFamilyUserDisabled) {
			http.Error(w, err.Error(), 403)
			return
		} else if err != nil {
			http.Error(w, "账号已创建，请重新登录", 500)
			return
		}
		writeJSON(w, 201, u)
	})
	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if a.loginLimited(r) {
			http.Error(w, "尝试过于频繁，请稍后再试", 429)
			return
		}
		var input struct {
			captchaInput
			Username, Password string
			RememberMe         bool `json:"rememberMe"`
		}
		if readJSON(w, r, &input) != nil || len(input.Password) > 72 || len(input.Username) > 100 {
			http.Error(w, "用户名或密码错误", 401)
			return
		}
		if !a.checkCaptcha(w, r, "login", input.captchaInput) {
			return
		}
		var u User
		var hash []byte
		var disabled bool
		err := a.store.reader().QueryRowContext(r.Context(), `SELECT id,username,display_name,email,phone,role,password_hash,
			EXISTS (SELECT 1 FROM disabled_family_users WHERE user_id=users.id)
			FROM users WHERE username=?`,
			strings.ToLower(strings.TrimSpace(input.Username))).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Phone, &u.Role, &hash, &disabled)
		if err != nil {
			hash = a.dummy
		}
		valid := bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) == nil
		if err != nil || !valid {
			http.Error(w, "用户名或密码错误", 401)
			return
		}
		if disabled {
			http.Error(w, errFamilyUserDisabled.Error(), 403)
			return
		}
		if err := a.session(w, r, u, input.RememberMe); errors.Is(err, errFamilyUserDisabled) {
			http.Error(w, err.Error(), 403)
			return
		} else if err != nil {
			http.Error(w, "登录失败", 500)
			return
		}
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("POST /api/auth/password/reset/send", a.sendPasswordResetCode)
	mux.HandleFunc("POST /api/auth/password/reset", a.resetPassword)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if expected := r.Header.Get("X-Wordy-Account"); expected != "" {
			if u, err := a.user(r); err == nil && u.ID != expected {
				http.Error(w, "账号已切换，请刷新页面", 409)
				return
			}
		}
		if c, err := r.Cookie(a.cookieName); err == nil {
			_, _ = a.store.Exec("DELETE FROM sessions WHERE hash=?", tokenHash(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: a.cookieName, Value: "", Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || os.Getenv("WORDY_COOKIE_SECURE") == "true", MaxAge: -1})
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/admin/auth/me", func(w http.ResponseWriter, r *http.Request) {
		admin, err := a.adminUser(r)
		if err != nil {
			http.Error(w, "请先登录平台管理后台", 401)
			return
		}
		writeJSON(w, 200, admin)
	})
	mux.HandleFunc("POST /api/admin/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if a.adminLoginLimited(r) {
			http.Error(w, "尝试过于频繁，请稍后再试", 429)
			return
		}
		var input struct {
			captchaInput
			Username, Password string
		}
		if readJSON(w, r, &input) != nil || len(input.Password) > 72 || len(input.Username) > 100 {
			http.Error(w, "用户名或密码错误", 401)
			return
		}
		if !a.checkCaptcha(w, r, "admin_login", input.captchaInput) {
			return
		}
		var admin PlatformAdmin
		var hash []byte
		err := a.store.reader().QueryRowContext(r.Context(), "SELECT id,username,display_name,password_hash FROM platform_admins WHERE username=?", strings.ToLower(strings.TrimSpace(input.Username))).Scan(&admin.ID, &admin.Username, &admin.DisplayName, &hash)
		if err != nil {
			hash = a.dummy
		}
		valid := bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) == nil
		if err != nil || !valid {
			http.Error(w, "用户名或密码错误", 401)
			return
		}
		admin.Role = "platform_admin"
		if a.adminSession(w, r, admin) != nil {
			http.Error(w, "登录失败", 500)
			return
		}
		writeJSON(w, 200, admin)
	})
	mux.HandleFunc("POST /api/admin/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if expected := r.Header.Get("X-Wordy-Account"); expected != "" {
			if admin, err := a.adminUser(r); err == nil && admin.ID != expected {
				http.Error(w, "管理员账号已切换，请刷新页面", 409)
				return
			}
		}
		if c, err := r.Cookie(a.adminCookieName); err == nil {
			_, _ = a.store.Exec("DELETE FROM admin_sessions WHERE hash=?", tokenHash(c.Value))
		}
		http.SetCookie(w, &http.Cookie{Name: a.adminCookieName, Value: "", Path: "/api/admin", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || os.Getenv("WORDY_COOKIE_SECURE") == "true", MaxAge: -1})
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
}

func readRecord(tx *sql.Tx, owner, kind, id string, value any) error {
	var body string
	if err := tx.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind=? AND id=?", owner, kind, id).Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}

func (a *authService) checkCaptcha(w http.ResponseWriter, r *http.Request, purpose string, input captchaInput) bool {
	if a.captchaPool(purpose).verify(input.CaptchaID, captchaBinding(purpose, requestPeer(r)), input.CaptchaCode, time.Now()) {
		return true
	}
	http.Error(w, "图形验证码错误或已失效，请输入新验证码", 400)
	return false
}
