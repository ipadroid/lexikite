package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	mailTypeAdminTest     = "admin_test"
	mailTypePasswordReset = "password_reset"

	mailStatusSending   = "sending"
	mailStatusAccepted  = "accepted"
	mailStatusFailed    = "failed"
	mailStatusUncertain = "uncertain"

	mailActorPlatformAdmin = "platform_admin"
	mailActorFamilyUser    = "family_user"

	mailStageConnect            = "connect"
	mailStageTLS                = "tls"
	mailStageGreeting           = "greeting"
	mailStageStartTLS           = "starttls"
	mailStageAuth               = "auth"
	mailStageEnvelope           = "envelope"
	mailStageData               = "data"
	mailStageDataCommit         = "data_commit"
	mailStageDelivery           = "delivery"
	mailStageProcessInterrupted = "process_interrupted"

	mailReasonConnectFailed     = "smtp_connect_failed"
	mailReasonTLSFailed         = "smtp_tls_failed"
	mailReasonGreetingFailed    = "smtp_greeting_failed"
	mailReasonStartTLSFailed    = "smtp_starttls_failed"
	mailReasonAuthUnsupported   = "smtp_auth_unsupported"
	mailReasonAuthFailed        = "smtp_auth_failed"
	mailReasonSenderRejected    = "smtp_sender_rejected"
	mailReasonRecipientRejected = "smtp_recipient_rejected"
	mailReasonDataRejected      = "smtp_data_rejected"
	mailReasonMessageRejected   = "smtp_message_rejected"
	mailReasonAckUncertain      = "smtp_ack_uncertain"
	mailReasonRequestInterrupt  = "request_interrupted"
	mailReasonProcessInterrupt  = "process_interrupted"
	mailReasonDeliveryFailed    = "smtp_delivery_failed"

	// 固定宽度 UTC 格式，保证 RFC3339 兼容且 SQLite 字典序与时间序严格一致。
	mailRecordTimeFormat = "2006-01-02T15:04:05.000000000Z"

	// 单次 SMTP 发送超时为 9 秒；超过 30 秒仍滞留 sending 视为异常中断并收敛为 uncertain。
	mailRecordStaleAfter = 30 * time.Second

	mailRecordHeaderID = "X-Wordy-Mail-Record-Id"
)

var allowedMailFailureStages = map[string]bool{
	mailStageConnect:            true,
	mailStageTLS:                true,
	mailStageGreeting:           true,
	mailStageStartTLS:           true,
	mailStageAuth:               true,
	mailStageEnvelope:           true,
	mailStageData:               true,
	mailStageDataCommit:         true,
	mailStageDelivery:           true,
	mailStageProcessInterrupted: true,
}

var mailFailureReasonSummaries = map[string]string{
	mailReasonConnectFailed:     "无法连接 SMTP 服务器",
	mailReasonTLSFailed:         "SMTP TLS 握手失败",
	mailReasonGreetingFailed:    "SMTP 服务器未就绪",
	mailReasonStartTLSFailed:    "SMTP STARTTLS 握手失败",
	mailReasonAuthUnsupported:   "SMTP 服务器不支持所需认证方式",
	mailReasonAuthFailed:        "SMTP 账号或授权码认证失败",
	mailReasonSenderRejected:    "SMTP 服务器拒绝发件邮箱",
	mailReasonRecipientRejected: "SMTP 服务器拒绝收件邮箱",
	mailReasonDataRejected:      "SMTP 服务器拒绝进入邮件提交阶段",
	mailReasonMessageRejected:   "SMTP 服务器拒绝接收邮件内容",
	mailReasonAckUncertain:      "邮件内容已提交，但未收到 SMTP 最终确认，结果不确定",
	mailReasonRequestInterrupt:  "发送过程中请求被中断或超时",
	mailReasonProcessInterrupt:  "发送过程中服务进程中断，无法确认 SMTP 是否已接收",
	mailReasonDeliveryFailed:    "SMTP 邮件投递失败",
}

// mailDeliveryError 封装受控的发送结果分类，避免在发送记录中泄露原始服务商响应文本。
type mailDeliveryError struct {
	outcome       string
	stage         string
	reason        string
	publicMessage string
}

func (e *mailDeliveryError) Error() string {
	return e.publicMessage
}

type mailActor struct {
	Type        string
	ID          string
	Username    string
	DisplayName string
}

type mailSendRecord struct {
	ID               string `json:"id"`
	ReferenceID      string `json:"referenceId"`
	CreatedAt        string `json:"createdAt"`
	CompletedAt      string `json:"completedAt,omitempty"`
	MailType         string `json:"mailType"`
	Status           string `json:"status"`
	RecipientMasked  string `json:"recipientMasked"`
	ActorType        string `json:"actorType"`
	ActorID          string `json:"actorId,omitempty"`
	ActorUsername    string `json:"actorUsername,omitempty"`
	ActorDisplayName string `json:"actorDisplayName,omitempty"`
	SenderEmail      string `json:"senderEmail"`
	SMTPHost         string `json:"smtpHost,omitempty"`
	SMTPPort         int    `json:"smtpPort,omitempty"`
	SMTPTLS          string `json:"smtpTls,omitempty"`
	DurationMS       int64  `json:"durationMs"`
	FailureStage     string `json:"failureStage,omitempty"`
	FailureReason    string `json:"failureReason,omitempty"`
	FailureSummary   string `json:"failureSummary,omitempty"`
}

type mailSendRecordPage struct {
	Records  []mailSendRecord `json:"records"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
}

type mailSendRecordQuery struct {
	FromUTC   string
	ToUTC     string
	MailType  string
	Status    string
	Keyword   string
	EmailHash string
	Page      int
	PageSize  int
}

func (s *store) initMailSendRecords() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS mail_send_records(
		id TEXT PRIMARY KEY,
		reference_id TEXT NOT NULL,
		created_at TEXT NOT NULL,
		completed_at TEXT NOT NULL DEFAULT '',
		mail_type TEXT NOT NULL,
		status TEXT NOT NULL,
		recipient_masked TEXT NOT NULL,
		recipient_hash TEXT NOT NULL,
		actor_type TEXT NOT NULL,
		actor_id TEXT NOT NULL DEFAULT '',
		actor_username TEXT NOT NULL DEFAULT '',
		actor_display_name TEXT NOT NULL DEFAULT '',
		sender_email TEXT NOT NULL,
		smtp_host TEXT NOT NULL DEFAULT '',
		smtp_port INTEGER NOT NULL DEFAULT 0,
		smtp_tls TEXT NOT NULL DEFAULT '',
		duration_ms INTEGER NOT NULL DEFAULT 0,
		failure_stage TEXT NOT NULL DEFAULT '',
		failure_reason TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS mail_send_records_created ON mail_send_records(created_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS mail_send_records_recipient_hash ON mail_send_records(recipient_hash, created_at DESC);
	CREATE INDEX IF NOT EXISTS mail_send_records_type_status ON mail_send_records(mail_type, status, created_at DESC);`)
	return err
}

// maskEmail 对收件人邮箱进行脱敏处理，绝不保留完整私密收件邮箱。
func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	at := strings.LastIndex(email, "@")
	if at <= 0 || at >= len(email)-1 {
		return "***"
	}
	local := email[:at]
	domain := strings.ToLower(email[at+1:])
	runes := []rune(local)
	switch len(runes) {
	case 1:
		return "*@" + domain
	case 2:
		return string(runes[0]) + "*@" + domain
	case 3:
		return string(runes[0]) + "**@" + domain
	default:
		return string(runes[0]) + "***" + string(runes[len(runes)-1]) + "@" + domain
	}
}

// recipientEmailHash 计算规范化收件邮箱的单向哈希，仅用于管理员按完整邮箱精确检索。
func recipientEmailHash(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	sum := sha256.Sum256([]byte("wordy-mail-recipient-v1:" + normalized))
	return hex.EncodeToString(sum[:])
}

func newMailReferenceID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "MS-" + strings.ToUpper(hex.EncodeToString(b))
}

func formatMailRecordTime(t time.Time) string {
	return t.UTC().Format(mailRecordTimeFormat)
}

func safeFailureSummary(reason string) string {
	return mailFailureReasonSummaries[reason]
}

// classifyDeliveryOutcome 将发送错误收敛为受控的状态、阶段和安全原因枚举。
func classifyDeliveryOutcome(err error, ctxErr error) (status, stage, reason string) {
	if err == nil {
		return mailStatusAccepted, "", ""
	}
	var deliveryErr *mailDeliveryError
	if errors.As(err, &deliveryErr) {
		outcome := deliveryErr.outcome
		if outcome != mailStatusFailed && outcome != mailStatusUncertain {
			outcome = mailStatusFailed
		}
		stage = deliveryErr.stage
		if !allowedMailFailureStages[stage] {
			stage = mailStageDelivery
		}
		reason = deliveryErr.reason
		if _, ok := mailFailureReasonSummaries[reason]; !ok {
			if outcome == mailStatusUncertain {
				reason = mailReasonAckUncertain
			} else {
				reason = mailReasonDeliveryFailed
			}
		}
		return outcome, stage, reason
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctxErr != nil {
		return mailStatusUncertain, mailStageDelivery, mailReasonRequestInterrupt
	}
	return mailStatusFailed, mailStageDelivery, mailReasonDeliveryFailed
}

// isSMTPRejectError 判断错误是否为 SMTP 服务器明确返回的 4xx/5xx 协议拒绝响应。
func isSMTPRejectError(err error) bool {
	var tpErr *textproto.Error
	return errors.As(err, &tpErr) && tpErr.Code >= 400
}

func (s *store) createMailSendRecord(ctx context.Context, mailType string, recipient string, actor mailActor, cfg smtpConfig, startedAt time.Time) (mailSendRecord, error) {
	record := mailSendRecord{
		ID:               randomID(),
		ReferenceID:      newMailReferenceID(),
		CreatedAt:        formatMailRecordTime(startedAt),
		MailType:         mailType,
		Status:           mailStatusSending,
		RecipientMasked:  maskEmail(recipient),
		ActorType:        actor.Type,
		ActorID:          actor.ID,
		ActorUsername:    actor.Username,
		ActorDisplayName: actor.DisplayName,
		SenderEmail:      cfg.From,
		SMTPHost:         cfg.Host,
		SMTPPort:         cfg.Port,
		SMTPTLS:          cfg.TLS,
	}
	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	_, err := s.ExecContext(ctx, `INSERT INTO mail_send_records(
		id, reference_id, created_at, completed_at, mail_type, status,
		recipient_masked, recipient_hash, actor_type, actor_id, actor_username, actor_display_name,
		sender_email, smtp_host, smtp_port, smtp_tls, duration_ms, failure_stage, failure_reason
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		record.ID, record.ReferenceID, record.CreatedAt, "", record.MailType, record.Status,
		record.RecipientMasked, recipientEmailHash(recipient), record.ActorType, record.ActorID, record.ActorUsername, record.ActorDisplayName,
		record.SenderEmail, record.SMTPHost, record.SMTPPort, record.SMTPTLS, 0, "", "",
	)
	return record, err
}

func (s *store) completeMailSendRecord(id, status, stage, reason string, startedAt, completedAt time.Time) error {
	duration := completedAt.Sub(startedAt).Milliseconds()
	if duration < 0 {
		duration = 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	_, err := s.ExecContext(ctx, `UPDATE mail_send_records
		SET status=?, completed_at=?, duration_ms=?, failure_stage=?, failure_reason=?
		WHERE id=? AND status=?`,
		status, formatMailRecordTime(completedAt), duration, stage, reason, id, mailStatusSending,
	)
	return err
}

// reconcileInterruptedMailSendRecords 将遗留在 sending 状态的记录收敛为 uncertain。
// before 为零值时收敛全部 sending 记录（用于进程启动恢复）；非零时仅收敛早于 before 的超时记录。
func (s *store) reconcileInterruptedMailSendRecords(before time.Time) error {
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	if before.IsZero() {
		_, err := s.ExecContext(ctx, `UPDATE mail_send_records
			SET status=?, completed_at=?, failure_stage=?, failure_reason=?
			WHERE status=?`,
			mailStatusUncertain, formatMailRecordTime(now), mailStageProcessInterrupted, mailReasonProcessInterrupt, mailStatusSending,
		)
		return err
	}
	_, err := s.ExecContext(ctx, `UPDATE mail_send_records
		SET status=?, completed_at=?, failure_stage=?, failure_reason=?
		WHERE status=? AND created_at<=?`,
		mailStatusUncertain, formatMailRecordTime(now), mailStageProcessInterrupted, mailReasonProcessInterrupt, mailStatusSending, formatMailRecordTime(before),
	)
	return err
}

func (s *store) listMailSendRecords(ctx context.Context, q mailSendRecordQuery) (mailSendRecordPage, error) {
	result := mailSendRecordPage{Records: []mailSendRecord{}, Page: q.Page, PageSize: q.PageSize}
	_ = s.reconcileInterruptedMailSendRecords(time.Now().UTC().Add(-mailRecordStaleAfter))

	where := []string{"1=1"}
	args := []any{}
	if q.FromUTC != "" {
		where = append(where, "created_at >= ?")
		args = append(args, q.FromUTC)
	}
	if q.ToUTC != "" {
		where = append(where, "created_at <= ?")
		args = append(args, q.ToUTC)
	}
	if q.MailType != "" {
		where = append(where, "mail_type = ?")
		args = append(args, q.MailType)
	}
	if q.Status != "" {
		where = append(where, "status = ?")
		args = append(args, q.Status)
	}
	if q.EmailHash != "" {
		where = append(where, "(recipient_hash = ? OR instr(lower(actor_username), lower(?)) > 0 OR instr(lower(actor_display_name), lower(?)) > 0)")
		args = append(args, q.EmailHash, q.Keyword, q.Keyword)
	} else if q.Keyword != "" {
		where = append(where, "(instr(lower(actor_username), lower(?)) > 0 OR instr(lower(actor_display_name), lower(?)) > 0 OR instr(lower(actor_id), lower(?)) > 0 OR instr(lower(reference_id), lower(?)) > 0)")
		args = append(args, q.Keyword, q.Keyword, q.Keyword, q.Keyword)
	}

	whereClause := " WHERE " + strings.Join(where, " AND ")
	// 前置 reconcileInterruptedMailSendRecords 会写状态，仍走写池（已在上方执行）；
	// 本函数其后为纯读事务，走读池。
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM mail_send_records"+whereClause, args...).Scan(&result.Total); err != nil {
		return result, err
	}

	offset := int64(q.Page-1) * int64(q.PageSize)
	queryArgs := append(append([]any{}, args...), q.PageSize, offset)
	rows, err := tx.QueryContext(ctx, `SELECT
		id, reference_id, created_at, completed_at, mail_type, status,
		recipient_masked, actor_type, actor_id, actor_username, actor_display_name,
		sender_email, smtp_host, smtp_port, smtp_tls, duration_ms, failure_stage, failure_reason
		FROM mail_send_records`+whereClause+` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return result, err
	}
	defer rows.Close()

	for rows.Next() {
		var rec mailSendRecord
		if err := rows.Scan(
			&rec.ID, &rec.ReferenceID, &rec.CreatedAt, &rec.CompletedAt, &rec.MailType, &rec.Status,
			&rec.RecipientMasked, &rec.ActorType, &rec.ActorID, &rec.ActorUsername, &rec.ActorDisplayName,
			&rec.SenderEmail, &rec.SMTPHost, &rec.SMTPPort, &rec.SMTPTLS, &rec.DurationMS, &rec.FailureStage, &rec.FailureReason,
		); err != nil {
			return result, err
		}
		rec.FailureSummary = safeFailureSummary(rec.FailureReason)
		result.Records = append(result.Records, rec)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *store) getMailSendRecord(ctx context.Context, id string) (mailSendRecord, error) {
	_ = s.reconcileInterruptedMailSendRecords(time.Now().UTC().Add(-mailRecordStaleAfter))
	var rec mailSendRecord
	err := s.QueryRowContext(ctx, `SELECT
		id, reference_id, created_at, completed_at, mail_type, status,
		recipient_masked, actor_type, actor_id, actor_username, actor_display_name,
		sender_email, smtp_host, smtp_port, smtp_tls, duration_ms, failure_stage, failure_reason
		FROM mail_send_records WHERE id=?`, id).Scan(
		&rec.ID, &rec.ReferenceID, &rec.CreatedAt, &rec.CompletedAt, &rec.MailType, &rec.Status,
		&rec.RecipientMasked, &rec.ActorType, &rec.ActorID, &rec.ActorUsername, &rec.ActorDisplayName,
		&rec.SenderEmail, &rec.SMTPHost, &rec.SMTPPort, &rec.SMTPTLS, &rec.DurationMS, &rec.FailureStage, &rec.FailureReason,
	)
	if err != nil {
		return rec, err
	}
	rec.FailureSummary = safeFailureSummary(rec.FailureReason)
	return rec, nil
}

// parseMailRecordBound 解析日期范围边界，兼容 YYYY-MM-DD 与 RFC3339。
func parseMailRecordBound(raw string, endOfDay bool) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}
	if len(raw) == 10 {
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("日期格式无效")
		}
		if endOfDay {
			t = t.Add(24*time.Hour - time.Nanosecond)
		}
		return t.UTC(), true, nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("时间格式无效")
	}
	return t.UTC(), true, nil
}

func (s *mailService) listSendRecords(w http.ResponseWriter, r *http.Request) {
	if currentAdmin(r) == nil {
		http.Error(w, "需要平台管理员权限", http.StatusForbidden)
		return
	}
	params := r.URL.Query()
	mailType := strings.TrimSpace(params.Get("type"))
	if mailType != "" && mailType != mailTypeAdminTest && mailType != mailTypePasswordReset {
		http.Error(w, "邮件类型筛选参数无效", http.StatusBadRequest)
		return
	}
	status := strings.TrimSpace(params.Get("status"))
	if status != "" && status != mailStatusAccepted && status != mailStatusFailed && status != mailStatusUncertain {
		http.Error(w, "发送状态筛选参数无效", http.StatusBadRequest)
		return
	}
	keyword := strings.TrimSpace(params.Get("q"))
	if utf8.RuneCountInString(keyword) > 254 {
		http.Error(w, "搜索关键词不能超过 254 个字符", http.StatusBadRequest)
		return
	}
	page, validPage := adminUsersPageParam(params.Get("page"), 1, 1<<31-1)
	pageSize, validPageSize := adminUsersPageParam(params.Get("pageSize"), 20, 100)
	if !validPage || !validPageSize {
		http.Error(w, "分页参数无效", http.StatusBadRequest)
		return
	}

	fromTime, hasFrom, err := parseMailRecordBound(params.Get("from"), false)
	if err != nil {
		http.Error(w, "开始日期格式无效", http.StatusBadRequest)
		return
	}
	toTime, hasTo, err := parseMailRecordBound(params.Get("to"), true)
	if err != nil {
		http.Error(w, "结束日期格式无效", http.StatusBadRequest)
		return
	}
	if !hasFrom && !hasTo {
		// 默认查询最近 7 天。
		fromTime = time.Now().UTC().Add(-7 * 24 * time.Hour)
		hasFrom = true
	}
	if hasFrom && hasTo && fromTime.After(toTime) {
		http.Error(w, "开始日期不能晚于结束日期", http.StatusBadRequest)
		return
	}

	query := mailSendRecordQuery{
		MailType: mailType,
		Status:   status,
		Keyword:  keyword,
		Page:     page,
		PageSize: pageSize,
	}
	if hasFrom {
		query.FromUTC = formatMailRecordTime(fromTime)
	}
	if hasTo {
		query.ToUTC = formatMailRecordTime(toTime)
	}
	if keyword != "" {
		if parsedEmail, valid := emailAddress(keyword); valid {
			query.EmailHash = recipientEmailHash(parsedEmail)
		}
	}

	result, err := s.auth.store.listMailSendRecords(r.Context(), query)
	if err != nil {
		http.Error(w, "无法加载邮件发送记录", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *mailService) getSendRecord(w http.ResponseWriter, r *http.Request) {
	if currentAdmin(r) == nil {
		http.Error(w, "需要平台管理员权限", http.StatusForbidden)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > 100 {
		http.Error(w, "发送记录不存在", http.StatusNotFound)
		return
	}
	rec, err := s.auth.store.getMailSendRecord(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "发送记录不存在", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "无法读取邮件发送记录详情", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}
