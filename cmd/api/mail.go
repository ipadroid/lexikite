package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const mailSetting = "smtp_settings_v1"
const mailCodeLifetime = 10 * time.Minute

type smtpConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	TLS      string `json:"tls"`
	Username string `json:"username"`
	From     string `json:"from"`
}

type savedSMTP struct {
	smtpConfig
	Secret string `json:"secret"`
}

type mailService struct {
	auth     *authService
	keyPath  string
	configMu sync.Mutex
	// codes 为密码重置验证码池（公共），adminCodes 为管理员测试邮件验证码池，两者不互通。
	codes        *challenges
	adminCodes   *challenges
	deliver      func(context.Context, smtpConfig, string, string, string) error
	deliverReset func(context.Context, smtpConfig, string, string, string) error
}

func newMailService(auth *authService, directory string) *mailService {
	service := &mailService{
		auth: auth, keyPath: filepath.Join(directory, "mail.key"),
		codes: newChallenges(), adminCodes: newChallengesWithCapacity(adminChallengeCapacity), deliver: deliverSMTP,
	}
	if auth != nil {
		auth.mail = service
		if auth.store != nil {
			// 服务启动时，将上次进程异常中断遗留的 sending 记录收敛为 uncertain。
			_ = auth.store.reconcileInterruptedMailSendRecords(time.Time{})
		}
	}
	return service
}

func (s *mailService) getConfig() (savedSMTP, bool, error) {
	var cfg savedSMTP
	var body string
	err := s.auth.store.QueryRow("SELECT value FROM app_settings WHERE key=?", mailSetting).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, false, nil
	}
	if err != nil {
		return cfg, false, err
	}
	err = json.Unmarshal([]byte(body), &cfg)
	return cfg, err == nil, err
}

var smtpHostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)

func emailAddress(value string) (string, bool) {
	value = strings.TrimSpace(value)
	for _, char := range value {
		if char < 33 || char > 126 {
			return "", false
		}
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil || len(value) > 254 || parsed.Address != value {
		return "", false
	}
	return value, true
}

func (s *mailService) encryption(create bool) (cipher.AEAD, error) {
	key, err := os.ReadFile(s.keyPath)
	if create && errors.Is(err, os.ErrNotExist) {
		// Publish a complete key without replacing one created by another process.
		key = make([]byte, 32)
		if _, randErr := secureRandRead(key); randErr != nil {
			return nil, fmt.Errorf("生成邮件密钥失败: %w", randErr)
		}
		tmp, tempErr := os.CreateTemp(filepath.Dir(s.keyPath), ".mail-key-")
		if tempErr != nil {
			return nil, tempErr
		}
		defer os.Remove(tmp.Name())
		_, writeErr := tmp.Write(key)
		closeErr := tmp.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			return nil, err
		}
		if err := os.Link(tmp.Name(), s.keyPath); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		key, err = os.ReadFile(s.keyPath)
	}
	if err != nil || len(key) != 32 {
		return nil, errors.New("邮件密钥不可用")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *mailService) seal(password string) (string, error) {
	aead, err := s.encryption(true)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := secureRandRead(nonce); err != nil {
		return "", fmt.Errorf("生成邮件加密随机数失败: %w", err)
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(password), nil)), nil
}

func (s *mailService) password(secret string) (string, error) {
	aead, err := s.encryption(false)
	if err != nil {
		return "", err
	}
	sealed, err := base64.RawStdEncoding.DecodeString(secret)
	if err != nil || len(sealed) < aead.NonceSize() {
		return "", errors.New("邮件授权码无效")
	}
	password, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], nil)
	return string(password), err
}

func mailConfigResponse(config savedSMTP, configured bool) any {
	return struct {
		smtpConfig
		Configured  bool `json:"configured"`
		HasPassword bool `json:"hasPassword"`
	}{config.smtpConfig, configured, config.Secret != ""}
}

func (s *mailService) settings(w http.ResponseWriter, r *http.Request) {
	config, configured, err := s.getConfig()
	if err != nil {
		http.Error(w, "无法读取邮件设置", 500)
		return
	}
	if !configured {
		config.Port, config.TLS = 465, "tls"
	}
	writeJSON(w, 200, mailConfigResponse(config, configured))
}

func (s *mailService) saveSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		smtpConfig
		Password string `json:"password"`
	}
	if readLimitedJSON(w, r, &input, 8192) != nil {
		http.Error(w, "邮件设置格式无效", 400)
		return
	}
	input.Host = strings.ToLower(strings.TrimSpace(input.Host))
	input.Username = strings.TrimSpace(input.Username)
	from, valid := emailAddress(input.From)
	if !valid || (!smtpHostname.MatchString(input.Host) && net.ParseIP(input.Host) == nil) ||
		input.Port < 1 || input.Port > 65535 || (input.TLS != "tls" && input.TLS != "starttls") ||
		input.Username == "" || len(input.Username) > 254 || len(input.Password) > 1024 ||
		strings.ContainsAny(input.Username+input.Password, "\r\n\x00") {
		http.Error(w, "请检查 SMTP 主机、端口、加密方式、登录账号和发件邮箱", 400)
		return
	}
	input.From = from
	s.configMu.Lock()
	defer s.configMu.Unlock()
	old, configured, err := s.getConfig()
	if err != nil {
		http.Error(w, "无法读取邮件设置", 500)
		return
	}
	secret := old.Secret
	if input.Password == "" && (secret == "" || old.Host != input.Host || old.Port != input.Port || old.TLS != input.TLS || old.Username != input.Username) {
		http.Error(w, "首次配置或变更 SMTP 连接时，请填写授权码", 400)
		return
	}
	passwordChanged := false
	if input.Password != "" {
		previousPassword, readErr := s.password(secret)
		passwordChanged = readErr != nil || previousPassword != input.Password
		if passwordChanged {
			secret, err = s.seal(input.Password)
			if err != nil {
				http.Error(w, "无法保存授权码，请检查服务器数据目录", 500)
				return
			}
		}
	}
	config := savedSMTP{smtpConfig: input.smtpConfig, Secret: secret}
	body, err := json.Marshal(config)
	if err != nil {
		http.Error(w, "无法保存邮件设置", 500)
		return
	}
	tx, err := s.auth.store.Begin()
	if err != nil {
		http.Error(w, "无法保存邮件设置", 500)
		return
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO app_settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", mailSetting, string(body)); err != nil {
		http.Error(w, "无法保存邮件设置", 500)
		return
	}
	changedFields := make([]string, 0, 6)
	changes := map[string]auditFieldChange{}
	if !configured || old.Host != config.Host {
		changedFields = append(changedFields, "host")
		var from any
		if configured {
			from = old.Host
		}
		changes["host"] = auditFieldChange{From: from, To: config.Host}
	}
	if !configured || old.Port != config.Port {
		changedFields = append(changedFields, "port")
		var from any
		if configured {
			from = old.Port
		}
		changes["port"] = auditFieldChange{From: from, To: config.Port}
	}
	if !configured || old.TLS != config.TLS {
		changedFields = append(changedFields, "tls")
		var from any
		if configured {
			from = old.TLS
		}
		changes["tls"] = auditFieldChange{From: from, To: config.TLS}
	}
	if !configured || old.From != config.From {
		changedFields = append(changedFields, "from")
		var from any
		if configured {
			from = old.From
		}
		changes["from"] = auditFieldChange{From: from, To: config.From}
	}
	// 登录账号与授权码均属于敏感凭证，仅记录字段名变更，绝不记录其值。
	if !configured || old.Username != config.Username {
		changedFields = append(changedFields, "username")
	}
	if passwordChanged {
		changedFields = append(changedFields, "password")
	}
	if len(changedFields) > 0 {
		if actor, ok := auditActorFromRequest(r); ok {
			action := "update"
			summary := "更新 SMTP 邮件配置"
			if !configured {
				action = "create"
				summary = "初始化 SMTP 邮件配置"
			}
			details := map[string]any{}
			if len(changes) > 0 {
				details["changes"] = changes
			}
			if passwordChanged {
				details["passwordUpdated"] = true
			}
			if err := insertAuditLogTx(tx, auditEntry{
				Actor:         actor,
				Area:          "platform",
				Module:        "mail",
				Action:        action,
				TargetType:    "smtp_settings",
				TargetID:      mailSetting,
				TargetLabel:   "SMTP 邮件配置",
				Summary:       summary,
				ChangedFields: changedFields,
				Details:       details,
			}); err != nil {
				http.Error(w, "无法保存邮件设置", 500)
				return
			}
		}
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, "无法保存邮件设置", 500)
		return
	}
	writeJSON(w, 200, mailConfigResponse(config, true))
}

func (s *mailService) sendCode(w http.ResponseWriter, r *http.Request) {
	var input struct{ Email string }
	if readLimitedJSON(w, r, &input, 4096) != nil {
		http.Error(w, "收件邮箱格式无效", 400)
		return
	}
	email, valid := emailAddress(input.Email)
	if !valid {
		http.Error(w, "请填写有效的收件邮箱", 400)
		return
	}
	config, enabled, err := s.getConfig()
	if err != nil {
		http.Error(w, "无法读取邮件设置", 500)
		return
	}
	if !enabled {
		http.Error(w, "请先保存 SMTP 设置", 409)
		return
	}
	admin := currentAdmin(r)
	if admin == nil {
		http.Error(w, "需要平台管理员权限", 403)
		return
	}
	user := admin
	binding := "mail-test:" + user.ID + ":" + strings.ToLower(email)
	if s.auth.otherLimited(hashedRateKey("mail-test:"+user.ID, strings.ToLower(email)), 1, time.Minute) || s.auth.otherLimited("mail-send:"+user.ID, 5, 10*time.Minute) {
		http.Error(w, "发送过于频繁，请稍后再试", 429)
		return
	}
	password, err := s.password(config.Secret)
	if err != nil {
		http.Error(w, "邮件授权码无法读取，请重新保存授权码", 500)
		return
	}
	code, err := randomDigits(6, 1000000)
	if err != nil {
		http.Error(w, "无法生成邮件验证码", 500)
		return
	}
	id, ok := s.adminCodes.issue(binding, code, time.Now(), mailCodeLifetime, 5)
	if !ok {
		http.Error(w, "验证码服务忙，请稍后重试", 429)
		return
	}
	startedAt := time.Now().UTC()
	record, err := s.auth.store.createMailSendRecord(r.Context(), mailTypeAdminTest, email, mailActor{
		Type:        mailActorPlatformAdmin,
		ID:          user.ID,
		Username:    user.Username,
		DisplayName: user.DisplayName,
	}, config.smtpConfig, startedAt)
	if err != nil {
		s.adminCodes.remove(id)
		http.Error(w, "无法记录邮件发送尝试", 500)
		return
	}
	w.Header().Set(mailRecordHeaderID, record.ID)
	err = s.deliver(r.Context(), config.smtpConfig, password, email, code)
	status, stage, reason := classifyDeliveryOutcome(err, r.Context().Err())
	if completeErr := s.auth.store.completeMailSendRecord(record.ID, status, stage, reason, startedAt, time.Now().UTC()); completeErr != nil {
		log.Printf("完成邮件发送记录 %s 失败: %v", record.ID, completeErr)
	}
	if err != nil {
		s.adminCodes.remove(id)
		http.Error(w, err.Error(), 502)
		return
	}
	writeJSON(w, 200, map[string]any{"challengeId": id, "expiresIn": int(mailCodeLifetime.Seconds())})
}

func (s *mailService) verifyCode(w http.ResponseWriter, r *http.Request) {
	var input struct{ Email, ChallengeID, Code string }
	if readLimitedJSON(w, r, &input, 4096) != nil {
		http.Error(w, "邮件验证码格式无效", 400)
		return
	}
	email, valid := emailAddress(input.Email)
	admin := currentAdmin(r)
	if admin == nil {
		http.Error(w, "需要平台管理员权限", 403)
		return
	}
	binding := "mail-test:" + admin.ID + ":" + strings.ToLower(email)
	if !valid || !s.adminCodes.verify(input.ChallengeID, binding, input.Code, time.Now()) {
		http.Error(w, "邮件验证码错误、已使用或已失效", 400)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *mailService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/mail/settings", s.settings)
	mux.HandleFunc("POST /api/admin/mail/settings", s.saveSettings)
	mux.HandleFunc("POST /api/admin/mail/code/send", s.sendCode)
	mux.HandleFunc("POST /api/admin/mail/code/verify", s.verifyCode)
	mux.HandleFunc("GET /api/admin/mail/records", s.listSendRecords)
	mux.HandleFunc("GET /api/admin/mail/records/{id}", s.getSendRecord)
}

func (s *mailService) sendPasswordResetForUser(ctx context.Context, actor mailActor, recipient, code string) error {
	config, enabled, err := s.getConfig()
	if err != nil {
		return errors.New("无法读取邮件设置")
	}
	if !enabled {
		return errMailNotConfigured
	}
	password, err := s.password(config.Secret)
	if err != nil {
		return errors.New("邮件服务配置异常，请联系管理员")
	}
	startedAt := time.Now().UTC()
	record, err := s.auth.store.createMailSendRecord(ctx, mailTypePasswordReset, recipient, actor, config.smtpConfig, startedAt)
	if err != nil {
		return errors.New("无法记录邮件发送尝试")
	}
	var sendErr error
	if s.deliverReset != nil {
		sendErr = s.deliverReset(ctx, config.smtpConfig, password, recipient, code)
	} else if s.deliver != nil && !isDefaultDeliverSMTP(s.deliver) {
		// 如果测试环境替换了 s.deliver，则优先复用该钩子；否则使用密码重置专用邮件模板。
		sendErr = s.deliver(ctx, config.smtpConfig, password, recipient, code)
	} else {
		sendErr = deliverPasswordResetSMTP(ctx, config.smtpConfig, password, recipient, code)
	}
	status, stage, reason := classifyDeliveryOutcome(sendErr, ctx.Err())
	if completeErr := s.auth.store.completeMailSendRecord(record.ID, status, stage, reason, startedAt, time.Now().UTC()); completeErr != nil {
		log.Printf("完成邮件发送记录 %s 失败: %v", record.ID, completeErr)
	}
	return sendErr
}

var errMailNotConfigured = errors.New("系统尚未配置邮件服务，请联系管理员")

func deliverSMTP(ctx context.Context, config smtpConfig, password, recipient, code string) error {
	return sendSMTPMessage(ctx, config, password, recipient,
		"Wordy verification code",
		"你的 Wordy 测试验证码为 "+code+"。10 分钟内有效，仅可使用一次。",
		&tls.Config{ServerName: config.Host, MinVersion: tls.VersionTLS12},
	)
}

func deliverPasswordResetSMTP(ctx context.Context, config smtpConfig, password, recipient, code string) error {
	return sendSMTPMessage(ctx, config, password, recipient,
		"Wordy 密码重置验证码",
		"你的 Wordy 密码重置验证码为 "+code+"。10 分钟内有效，仅可使用一次。如非本人操作，请忽略此邮件。",
		&tls.Config{ServerName: config.Host, MinVersion: tls.VersionTLS12},
	)
}

func sendSMTP(ctx context.Context, config smtpConfig, password, recipient, code string, tlsConfig *tls.Config) error {
	return sendSMTPMessage(ctx, config, password, recipient,
		"Wordy verification code",
		"你的 Wordy 测试验证码为 "+code+"。10 分钟内有效，仅可使用一次。",
		tlsConfig,
	)
}

func sendSMTPMessage(ctx context.Context, config smtpConfig, password, recipient, subject, textBody string, tlsConfig *tls.Config) error {
	parentCtx := ctx
	smtpCtx, cancel := context.WithTimeout(parentCtx, 9*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(smtpCtx, "tcp", net.JoinHostPort(config.Host, strconv.Itoa(config.Port)))
	if err != nil {
		reason := mailReasonConnectFailed
		if parentCtx.Err() != nil {
			reason = mailReasonRequestInterrupt
		}
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageConnect,
			reason:        reason,
			publicMessage: "无法连接 SMTP 服务器，请检查主机、端口与网络",
		}
	}
	defer conn.Close()
	stop := context.AfterFunc(smtpCtx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := smtpCtx.Deadline()
	_ = conn.SetDeadline(deadline)
	var transport net.Conn = conn
	if config.TLS == "tls" {
		encrypted := tls.Client(conn, tlsConfig)
		if encrypted.HandshakeContext(smtpCtx) != nil {
			return &mailDeliveryError{
				outcome:       mailStatusFailed,
				stage:         mailStageTLS,
				reason:        mailReasonTLSFailed,
				publicMessage: "SMTP TLS 握手失败，请检查端口和服务器证书",
			}
		}
		transport = encrypted
	}
	client, err := smtp.NewClient(transport, config.Host)
	if err != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageGreeting,
			reason:        mailReasonGreetingFailed,
			publicMessage: "SMTP 服务器未就绪，请检查端口与加密方式",
		}
	}
	defer client.Close()
	if config.TLS == "starttls" && client.StartTLS(tlsConfig) != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageStartTLS,
			reason:        mailReasonStartTLSFailed,
			publicMessage: "SMTP STARTTLS 握手失败，请检查端口和服务器证书",
		}
	}
	available, mechanisms := client.Extension("AUTH")
	if !available {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageAuth,
			reason:        mailReasonAuthUnsupported,
			publicMessage: "SMTP 服务器未提供账号认证",
		}
	}
	var auth smtp.Auth
	for _, option := range strings.Fields(strings.ToUpper(mechanisms)) {
		if option == "PLAIN" {
			auth = smtp.PlainAuth("", config.Username, password, config.Host)
			break
		}
		if option == "LOGIN" {
			auth = smtpLogin{config.Username, password}
		}
	}
	if auth == nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageAuth,
			reason:        mailReasonAuthUnsupported,
			publicMessage: "SMTP 服务器不支持 PLAIN 或 LOGIN 认证",
		}
	}
	if client.Auth(auth) != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageAuth,
			reason:        mailReasonAuthFailed,
			publicMessage: "SMTP 认证失败，请检查账号及授权码",
		}
	}
	if client.Mail(config.From) != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageEnvelope,
			reason:        mailReasonSenderRejected,
			publicMessage: "SMTP 服务器拒绝发件人或收件人",
		}
	}
	if client.Rcpt(recipient) != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageEnvelope,
			reason:        mailReasonRecipientRejected,
			publicMessage: "SMTP 服务器拒绝发件人或收件人",
		}
	}
	message, err := client.Data()
	if err != nil {
		return &mailDeliveryError{
			outcome:       mailStatusFailed,
			stage:         mailStageData,
			reason:        mailReasonDataRejected,
			publicMessage: "SMTP 服务器拒绝邮件内容",
		}
	}
	body := base64.StdEncoding.EncodeToString([]byte(textBody))
	var encoded strings.Builder
	for len(body) > 76 {
		encoded.WriteString(body[:76] + "\r\n")
		body = body[76:]
	}
	encoded.WriteString(body + "\r\n")
	encodedSubject := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(subject)) + "?="
	_, writeErr := fmt.Fprintf(message, "From: <%s>\r\nTo: <%s>\r\nDate: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s", config.From, recipient, time.Now().UTC().Format(time.RFC1123Z), encodedSubject, encoded.String())
	if writeErr != nil {
		reason := mailReasonAckUncertain
		if parentCtx.Err() != nil {
			reason = mailReasonRequestInterrupt
		}
		return &mailDeliveryError{
			outcome:       mailStatusUncertain,
			stage:         mailStageDataCommit,
			reason:        reason,
			publicMessage: "SMTP 服务器未确认邮件发送成功",
		}
	}
	if closeErr := message.Close(); closeErr != nil {
		if isSMTPRejectError(closeErr) {
			return &mailDeliveryError{
				outcome:       mailStatusFailed,
				stage:         mailStageDataCommit,
				reason:        mailReasonMessageRejected,
				publicMessage: "SMTP 服务器未确认邮件发送成功",
			}
		}
		reason := mailReasonAckUncertain
		if parentCtx.Err() != nil {
			reason = mailReasonRequestInterrupt
		}
		return &mailDeliveryError{
			outcome:       mailStatusUncertain,
			stage:         mailStageDataCommit,
			reason:        reason,
			publicMessage: "SMTP 服务器未确认邮件发送成功",
		}
	}
	return nil
}

type smtpLogin struct{ username, password string }

func (a smtpLogin) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("SMTP authentication requires TLS")
	}
	return "LOGIN", nil, nil
}

func (a smtpLogin) Next(prompt []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(string(prompt))) {
	case "username:":
		return []byte(a.username), nil
	case "password:":
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected SMTP login prompt")
	}
}
