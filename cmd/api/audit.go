package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// auditActor 表示从服务端受信任会话中提取的操作人信息，严禁信任客户端传入字段。
type auditActor struct {
	Type        string
	ID          string
	Name        string
	SessionMode string
	LearnerID   string
}

// auditEntry 表示一条待持久化的系统操作审计记录。
type auditEntry struct {
	Actor         auditActor
	Area          string
	Module        string
	Action        string
	TargetType    string
	TargetID      string
	TargetLabel   string
	Summary       string
	ChangedFields []string
	Details       map[string]any
}

// auditLogRecord 表示返回给平台管理后台的只读审计日志条目。
type auditLogRecord struct {
	ID            int64          `json:"id"`
	CreatedAt     string         `json:"createdAt"`
	ActorType     string         `json:"actorType"`
	ActorID       string         `json:"actorId"`
	ActorName     string         `json:"actorName"`
	SessionMode   string         `json:"sessionMode,omitempty"`
	LearnerID     string         `json:"learnerId,omitempty"`
	Area          string         `json:"area"`
	Module        string         `json:"module"`
	Action        string         `json:"action"`
	TargetType    string         `json:"targetType"`
	TargetID      string         `json:"targetId"`
	TargetLabel   string         `json:"targetLabel,omitempty"`
	Summary       string         `json:"summary"`
	ChangedFields []string       `json:"changedFields"`
	Details       map[string]any `json:"details"`
}

// auditLogPage 表示分页查询结果。
type auditLogPage struct {
	Items    []auditLogRecord `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
}

// auditLogQuery 表示审计日志查询筛选条件。
type auditLogQuery struct {
	DateFrom  string
	DateTo    string
	ActorType string
	Actor     string
	Module    string
	Action    string
	Target    string
	Page      int
	PageSize  int
}

// auditFieldChange 表示白名单安全字段的变更前后值。
type auditFieldChange struct {
	From any `json:"from"`
	To   any `json:"to"`
}

func (s *store) initAuditLogs() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS audit_logs(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at TEXT NOT NULL,
		actor_type TEXT NOT NULL,
		actor_id TEXT NOT NULL,
		actor_name TEXT NOT NULL,
		session_mode TEXT NOT NULL DEFAULT '',
		learner_id TEXT NOT NULL DEFAULT '',
		area TEXT NOT NULL,
		module TEXT NOT NULL,
		action TEXT NOT NULL,
		target_type TEXT NOT NULL,
		target_id TEXT NOT NULL,
		target_label TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		changed_fields TEXT NOT NULL DEFAULT '[]',
		details TEXT NOT NULL DEFAULT '{}'
	);
	CREATE INDEX IF NOT EXISTS audit_logs_created_at ON audit_logs(created_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS audit_logs_module_action ON audit_logs(module, action, created_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS audit_logs_actor ON audit_logs(actor_type, actor_id, created_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS audit_logs_target ON audit_logs(target_id, created_at DESC, id DESC);`)
	return err
}

// auditActorFromRequest 从服务端已校验的请求上下文中提取受信任操作人。
func auditActorFromRequest(r *http.Request) (auditActor, bool) {
	if r == nil {
		return auditActor{}, false
	}
	if admin := currentAdmin(r); admin != nil {
		return auditActor{
			Type: "platform",
			ID:   admin.ID,
			Name: admin.Username,
		}, true
	}
	if u := currentUser(r); u != nil {
		return auditActor{
			Type:        "family",
			ID:          u.ID,
			Name:        u.Username,
			SessionMode: normalizeSessionMode(u.SessionMode),
		}, true
	}
	return auditActor{}, false
}

// withLearner 在有明确学习档案语义的写操作（如自主组卷）上附加受信任的学习档案 ID。
func (a auditActor) withLearner(learnerID string) auditActor {
	a.LearnerID = strings.TrimSpace(learnerID)
	return a
}

// auditAreaForOwner 根据数据归属空间推导审计域。
func auditAreaForOwner(owner string, actor auditActor) string {
	if owner == "@public" {
		return "public"
	}
	if actor.Type == "platform" {
		return "platform"
	}
	return "personal"
}

// truncateAuditText 安全截断文本并移除控制字符，避免日志注入或单条记录膨胀。
func truncateAuditText(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}

// auditSensitiveKey 检查键名是否命中敏感凭证关键词（纵深防御，防止密钥/密码/验证码/令牌意外写入详情）。
func auditSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, token := range []string{
		"password", "secret", "pin", "token", "cookie", "authorization",
		"captcha", "credential", "passcode", "verifycode", "resetcode",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// sanitizeAuditMap 对写入 details 的结构进行纵深清洗，过滤任何敏感键或超长字符串。
func sanitizeAuditMap(input map[string]any) map[string]any {
	if len(input) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		if auditSensitiveKey(key) && key != "passwordUpdated" {
			continue
		}
		out[key] = sanitizeAuditValue(value)
	}
	return out
}

func sanitizeAuditValue(value any) any {
	switch v := value.(type) {
	case nil, bool, int, int64, float64:
		return v
	case string:
		return truncateAuditText(v, 160)
	case []string:
		if len(v) == 0 {
			return []string{}
		}
		limit := min(len(v), 50)
		cp := make([]string, limit)
		for i := 0; i < limit; i++ {
			cp[i] = truncateAuditText(v[i], 120)
		}
		return cp
	case auditFieldChange:
		return auditFieldChange{
			From: sanitizeAuditValue(v.From),
			To:   sanitizeAuditValue(v.To),
		}
	case map[string]auditFieldChange:
		out := make(map[string]auditFieldChange, len(v))
		for k, ch := range v {
			if auditSensitiveKey(k) {
				continue
			}
			out[k] = auditFieldChange{
				From: sanitizeAuditValue(ch.From),
				To:   sanitizeAuditValue(ch.To),
			}
		}
		return out
	case map[string]any:
		return sanitizeAuditMap(v)
	default:
		return v
	}
}

// diffAuditStruct 对比前后结构体（经 JSON 归一化），返回所有实际变更字段名以及显式白名单内的安全值变更。
// 通过 JSON 映射对比，天然支持未来新增字段（如 tags/labels）自动进入 changedFields，
// 同时只有显式列入 safeValueFields 白名单的字段才会输出 from/to 值，确保私密内容绝不泄露。
func diffAuditStruct(before, after any, ignoreFields map[string]bool, safeValueFields map[string]bool) ([]string, map[string]auditFieldChange) {
	beforeMap := structToAuditMap(before)
	afterMap := structToAuditMap(after)

	keySet := make(map[string]bool, len(beforeMap)+len(afterMap))
	for k := range beforeMap {
		if !ignoreFields[k] {
			keySet[k] = true
		}
	}
	for k := range afterMap {
		if !ignoreFields[k] {
			keySet[k] = true
		}
	}

	changed := make([]string, 0)
	changes := make(map[string]auditFieldChange)
	for k := range keySet {
		bv := normalizeAuditComparable(beforeMap[k])
		av := normalizeAuditComparable(afterMap[k])
		if reflect.DeepEqual(bv, av) {
			continue
		}
		changed = append(changed, k)
		if safeValueFields[k] && !auditSensitiveKey(k) {
			changes[k] = auditFieldChange{
				From: sanitizeAuditValue(bv),
				To:   sanitizeAuditValue(av),
			}
		}
	}
	sort.Strings(changed)
	return changed, changes
}

// createdAuditFields 提取新建实体的非空有效字段名以及白名单安全值。
func createdAuditFields(after any, ignoreFields map[string]bool, safeValueFields map[string]bool) ([]string, map[string]auditFieldChange) {
	afterMap := structToAuditMap(after)
	changed := make([]string, 0, len(afterMap))
	changes := make(map[string]auditFieldChange)
	for k, raw := range afterMap {
		if ignoreFields[k] {
			continue
		}
		av := normalizeAuditComparable(raw)
		if isAuditZero(av) {
			continue
		}
		changed = append(changed, k)
		if safeValueFields[k] && !auditSensitiveKey(k) {
			changes[k] = auditFieldChange{
				From: nil,
				To:   sanitizeAuditValue(av),
			}
		}
	}
	sort.Strings(changed)
	return changed, changes
}

func structToAuditMap(value any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func normalizeAuditComparable(value any) any {
	switch v := value.(type) {
	case nil:
		return nil
	case []any:
		if len(v) == 0 {
			return nil
		}
		return v
	case map[string]any:
		if len(v) == 0 {
			return nil
		}
		return v
	case string:
		if v == "" {
			return nil
		}
		return v
	case bool:
		if !v {
			return false
		}
		return true
	case float64:
		if v == 0 {
			return float64(0)
		}
		return v
	default:
		return v
	}
}

func isAuditZero(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

// insertAuditLogTx 在当前业务事务内原子写入一条审计日志。
// 若无受信任操作人（例如未启用账号体系的单机测试调用），则安全跳过，避免写入伪造主体。
func insertAuditLogTx(tx *sql.Tx, entry auditEntry) error {
	if tx == nil || entry.Actor.Type == "" || entry.Actor.ID == "" {
		return nil
	}
	changedFields := entry.ChangedFields
	if changedFields == nil {
		changedFields = []string{}
	}
	// 去重并排序，保证输出稳定
	fieldSet := make(map[string]bool, len(changedFields))
	dedupFields := make([]string, 0, len(changedFields))
	for _, f := range changedFields {
		f = strings.TrimSpace(f)
		if f != "" && !fieldSet[f] {
			fieldSet[f] = true
			dedupFields = append(dedupFields, f)
		}
	}
	sort.Strings(dedupFields)
	fieldsJSON, err := json.Marshal(dedupFields)
	if err != nil {
		return err
	}
	safeDetails := sanitizeAuditMap(entry.Details)
	detailsJSON, err := json.Marshal(safeDetails)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	_, err = tx.Exec(`INSERT INTO audit_logs(
		created_at, actor_type, actor_id, actor_name, session_mode, learner_id,
		area, module, action, target_type, target_id, target_label, summary, changed_fields, details
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		now,
		entry.Actor.Type,
		entry.Actor.ID,
		truncateAuditText(entry.Actor.Name, 80),
		entry.Actor.SessionMode,
		entry.Actor.LearnerID,
		entry.Area,
		entry.Module,
		entry.Action,
		entry.TargetType,
		truncateAuditText(entry.TargetID, 120),
		truncateAuditText(entry.TargetLabel, 120),
		truncateAuditText(entry.Summary, 200),
		string(fieldsJSON),
		string(detailsJSON),
	)
	return err
}

// limitedIDList 将批量操作的受影响 ID 列表截断在安全上限内，避免单条审计日志过大。
func limitedIDList(ids []string, limit int) []string {
	if len(ids) == 0 {
		return []string{}
	}
	if len(ids) <= limit {
		cp := make([]string, len(ids))
		copy(cp, ids)
		return cp
	}
	cp := make([]string, limit)
	copy(cp, ids[:limit])
	return cp
}

// 各实体审计白名单配置：严格区分公共库与个人私密内容。
var (
	auditIgnoreTransient = map[string]bool{"restore": true, "id": true}

	collectionPrivateSafeFields = map[string]bool{
		"archived":        true,
		"deleted":         true,
		"courseSectionId": true,
		"sortOrder":       true,
		"sourceId":        true,
	}
	collectionPublicSafeFields = map[string]bool{
		"name":            true,
		"description":     true,
		"published":       true,
		"archived":        true,
		"deleted":         true,
		"courseSectionId": true,
		"unitCode":        true,
		"sortOrder":       true,
		"sourceId":        true,
	}

	cardPrivateSafeFields = map[string]bool{
		"collectionId": true,
		"type":         true,
		"sortOrder":    true,
		"deleted":      true,
	}
	cardPublicSafeFields = map[string]bool{
		"collectionId": true,
		"word":         true,
		"meaning":      true,
		"ipa":          true,
		"type":         true,
		"sortOrder":    true,
		"deleted":      true,
	}

	coursePrivateSafeFields = map[string]bool{
		"archived":  true,
		"deleted":   true,
		"sortOrder": true,
		"sourceId":  true,
	}
	coursePublicSafeFields = map[string]bool{
		"name":        true,
		"description": true,
		"publisher":   true,
		"stage":       true,
		"archived":    true,
		"deleted":     true,
		"sortOrder":   true,
		"sourceId":    true,
	}

	sectionPrivateSafeFields = map[string]bool{
		"courseId":  true,
		"archived":  true,
		"deleted":   true,
		"sortOrder": true,
		"sourceId":  true,
	}
	sectionPublicSafeFields = map[string]bool{
		"courseId":    true,
		"name":        true,
		"code":        true,
		"description": true,
		"published":   true,
		"archived":    true,
		"deleted":     true,
		"sortOrder":   true,
		"sourceId":    true,
	}

	learnerPrivateSafeFields = map[string]bool{
		"roleType": true,
		"archived": true,
	}
)

// adminAuditRoutes 注册平台管理员专用的只读系统日志查询接口。
func (a *authService) adminAuditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/admin/audit-logs", a.listAdminAuditLogs)
}

func parseAuditDateBound(raw string, endOfDay bool) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if len(raw) == 10 {
		t, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return "", false
		}
		if endOfDay {
			t = t.Add(24 * time.Hour)
		}
		return t.UTC().Format("2006-01-02T15:04:05.000000000Z"), true
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05.000000000Z"), true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05.000000000Z"), true
	}
	return "", false
}

func (a *authService) listAdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	if currentAdmin(r) == nil {
		http.Error(w, "需要平台管理员权限", http.StatusForbidden)
		return
	}
	params := r.URL.Query()
	page, validPage := adminUsersPageParam(params.Get("page"), 1, 1<<31-1)
	pageSize, validPageSize := adminUsersPageParam(params.Get("pageSize"), 20, 100)
	if !validPage || !validPageSize {
		http.Error(w, "分页参数无效", http.StatusBadRequest)
		return
	}
	dateFromRaw := strings.TrimSpace(params.Get("dateFrom"))
	dateToRaw := strings.TrimSpace(params.Get("dateTo"))
	dateToExclusive := len(dateToRaw) == 10
	dateFrom, okFrom := parseAuditDateBound(dateFromRaw, false)
	dateTo, okTo := parseAuditDateBound(dateToRaw, dateToExclusive)
	if !okFrom || !okTo {
		http.Error(w, "日期筛选格式无效，请使用 YYYY-MM-DD 或 RFC3339 时间", http.StatusBadRequest)
		return
	}
	if dateFrom != "" && dateTo != "" && (dateFrom > dateTo || (dateToExclusive && dateFrom == dateTo)) {
		http.Error(w, "开始日期不能晚于结束日期", http.StatusBadRequest)
		return
	}
	actorType := strings.TrimSpace(params.Get("actorType"))
	if actorType != "" && actorType != "family" && actorType != "platform" {
		http.Error(w, "操作人类型筛选无效", http.StatusBadRequest)
		return
	}
	actor := strings.TrimSpace(params.Get("actor"))
	module := strings.TrimSpace(params.Get("module"))
	action := strings.TrimSpace(params.Get("action"))
	target := strings.TrimSpace(params.Get("target"))
	for _, value := range []string{actor, module, action, target} {
		if utf8.RuneCountInString(value) > 100 {
			http.Error(w, "筛选关键词不能超过 100 个字符", http.StatusBadRequest)
			return
		}
	}
	query := auditLogQuery{
		DateFrom:  dateFrom,
		DateTo:    dateTo,
		ActorType: actorType,
		Actor:     actor,
		Module:    module,
		Action:    action,
		Target:    target,
		Page:      page,
		PageSize:  pageSize,
	}
	result, err := a.store.listAuditLogs(r.Context(), query, dateToExclusive)
	if err != nil {
		http.Error(w, "无法加载系统日志", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *store) listAuditLogs(ctx context.Context, q auditLogQuery, dateToExclusive bool) (auditLogPage, error) {
	result := auditLogPage{Items: []auditLogRecord{}, Page: q.Page, PageSize: q.PageSize}
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	clauses := []string{"1=1"}
	args := []any{}
	if q.DateFrom != "" {
		clauses = append(clauses, "created_at >= ?")
		args = append(args, q.DateFrom)
	}
	if q.DateTo != "" {
		if dateToExclusive {
			clauses = append(clauses, "created_at < ?")
		} else {
			clauses = append(clauses, "created_at <= ?")
		}
		args = append(args, q.DateTo)
	}
	if q.ActorType != "" {
		clauses = append(clauses, "actor_type = ?")
		args = append(args, q.ActorType)
	}
	if q.Actor != "" {
		clauses = append(clauses, "(instr(lower(actor_name), lower(?)) > 0 OR instr(lower(actor_id), lower(?)) > 0)")
		args = append(args, q.Actor, q.Actor)
	}
	if q.Module != "" {
		clauses = append(clauses, "module = ?")
		args = append(args, q.Module)
	}
	if q.Action != "" {
		clauses = append(clauses, "action = ?")
		args = append(args, q.Action)
	}
	if q.Target != "" {
		clauses = append(clauses, "(instr(lower(target_id), lower(?)) > 0 OR instr(lower(target_label), lower(?)) > 0 OR instr(lower(summary), lower(?)) > 0)")
		args = append(args, q.Target, q.Target, q.Target)
	}

	where := " FROM audit_logs WHERE " + strings.Join(clauses, " AND ")
	if err := tx.QueryRowContext(ctx, "SELECT count(*)"+where, args...).Scan(&result.Total); err != nil {
		return result, err
	}

	offset := int64(q.Page-1) * int64(q.PageSize)
	selectArgs := append(append([]any{}, args...), q.PageSize, offset)
	rows, err := tx.QueryContext(ctx, `SELECT
		id, created_at, actor_type, actor_id, actor_name, session_mode, learner_id,
		area, module, action, target_type, target_id, target_label, summary, changed_fields, details`+
		where+" ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", selectArgs...)
	if err != nil {
		return result, err
	}
	defer rows.Close()

	for rows.Next() {
		var rec auditLogRecord
		var fieldsRaw, detailsRaw string
		if err := rows.Scan(
			&rec.ID, &rec.CreatedAt, &rec.ActorType, &rec.ActorID, &rec.ActorName, &rec.SessionMode, &rec.LearnerID,
			&rec.Area, &rec.Module, &rec.Action, &rec.TargetType, &rec.TargetID, &rec.TargetLabel, &rec.Summary,
			&fieldsRaw, &detailsRaw,
		); err != nil {
			return result, err
		}
		if err := json.Unmarshal([]byte(fieldsRaw), &rec.ChangedFields); err != nil || rec.ChangedFields == nil {
			rec.ChangedFields = []string{}
		}
		if err := json.Unmarshal([]byte(detailsRaw), &rec.Details); err != nil || rec.Details == nil {
			rec.Details = map[string]any{}
		}
		result.Items = append(result.Items, rec)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return result, err
	}
	return result, nil
}

// buildCollectionAuditEntry 构造卡片库变更审计记录；无实际变更时返回 ok=false。
func buildCollectionAuditEntry(actor auditActor, owner string, previous Collection, exists bool, current Collection, detachedCards int64) (auditEntry, bool) {
	isPublic := owner == "@public"
	safeFields := collectionPrivateSafeFields
	targetLabel := "个人卡片库"
	scopePrefix := "个人卡片库"
	if isPublic {
		safeFields = collectionPublicSafeFields
		targetLabel = truncateAuditText(current.Name, 80)
		scopePrefix = "公共卡片库"
	}
	var changedFields []string
	var changes map[string]auditFieldChange
	action := "update"
	if !exists {
		if current.Deleted {
			action = "delete"
		} else {
			action = "create"
		}
		changedFields, changes = createdAuditFields(current, auditIgnoreTransient, safeFields)
	} else {
		changedFields, changes = diffAuditStruct(previous, current, auditIgnoreTransient, safeFields)
		if len(changedFields) == 0 && detachedCards == 0 {
			return auditEntry{}, false
		}
		switch {
		case !previous.Deleted && current.Deleted:
			action = "delete"
		case previous.Deleted && !current.Deleted:
			action = "restore"
		case !previous.Archived && current.Archived:
			action = "archive"
		case previous.Archived && !current.Archived:
			action = "unarchive"
		case isPublic && !previous.Published && current.Published:
			action = "publish"
		case isPublic && previous.Published && !current.Published:
			action = "unpublish"
		default:
			action = "update"
		}
	}
	details := map[string]any{}
	if len(changes) > 0 {
		details["changes"] = changes
	}
	if detachedCards > 0 {
		details["detachedCards"] = detachedCards
	}
	summary := auditActionVerb(action) + scopePrefix
	if isPublic && targetLabel != "" {
		summary += "「" + targetLabel + "」"
	}
	return auditEntry{
		Actor:         actor,
		Area:          auditAreaForOwner(owner, actor),
		Module:        "collections",
		Action:        action,
		TargetType:    "collection",
		TargetID:      current.ID,
		TargetLabel:   targetLabel,
		Summary:       summary,
		ChangedFields: changedFields,
		Details:       details,
	}, true
}

// buildCardAuditEntry 构造卡片变更审计记录；无实际变更时返回 ok=false。
func buildCardAuditEntry(actor auditActor, owner string, previous Card, exists bool, current Card) (auditEntry, bool) {
	isPublic := owner == "@public"
	safeFields := cardPrivateSafeFields
	targetLabel := "个人卡片"
	scopePrefix := "个人卡片"
	if isPublic {
		safeFields = cardPublicSafeFields
		targetLabel = truncateAuditText(current.Word, 80)
		scopePrefix = "公共卡片"
	}
	var changedFields []string
	var changes map[string]auditFieldChange
	action := "update"
	if !exists {
		if current.Deleted {
			action = "delete"
		} else {
			action = "create"
		}
		changedFields, changes = createdAuditFields(current, auditIgnoreTransient, safeFields)
	} else {
		changedFields, changes = diffAuditStruct(previous, current, auditIgnoreTransient, safeFields)
		if len(changedFields) == 0 {
			return auditEntry{}, false
		}
		switch {
		case !previous.Deleted && current.Deleted:
			action = "delete"
		case previous.Deleted && !current.Deleted:
			action = "restore"
		default:
			action = "update"
		}
	}
	details := map[string]any{}
	if len(changes) > 0 {
		details["changes"] = changes
	}
	summary := auditActionVerb(action) + scopePrefix
	if isPublic && targetLabel != "" {
		summary += "「" + targetLabel + "」"
	}
	return auditEntry{
		Actor:         actor,
		Area:          auditAreaForOwner(owner, actor),
		Module:        "cards",
		Action:        action,
		TargetType:    "card",
		TargetID:      current.ID,
		TargetLabel:   targetLabel,
		Summary:       summary,
		ChangedFields: changedFields,
		Details:       details,
	}, true
}

// buildCourseAuditEntry 构造教材变更审计记录；无实际变更时返回 ok=false。
func buildCourseAuditEntry(actor auditActor, owner string, previous Course, exists bool, current Course, deletedSections, detachedCollections int) (auditEntry, bool) {
	isPublic := owner == "@public"
	safeFields := coursePrivateSafeFields
	targetLabel := "个人教材"
	scopePrefix := "个人教材"
	if isPublic {
		safeFields = coursePublicSafeFields
		targetLabel = truncateAuditText(current.Name, 80)
		scopePrefix = "公共教材"
	}
	var changedFields []string
	var changes map[string]auditFieldChange
	action := "update"
	if !exists {
		if current.Deleted {
			action = "delete"
		} else {
			action = "create"
		}
		changedFields, changes = createdAuditFields(current, auditIgnoreTransient, safeFields)
	} else {
		changedFields, changes = diffAuditStruct(previous, current, auditIgnoreTransient, safeFields)
		if len(changedFields) == 0 && deletedSections == 0 && detachedCollections == 0 {
			return auditEntry{}, false
		}
		switch {
		case !previous.Deleted && current.Deleted:
			action = "delete"
		case previous.Deleted && !current.Deleted:
			action = "restore"
		case !previous.Archived && current.Archived:
			action = "archive"
		case previous.Archived && !current.Archived:
			action = "unarchive"
		default:
			action = "update"
		}
	}
	details := map[string]any{}
	if len(changes) > 0 {
		details["changes"] = changes
	}
	if deletedSections > 0 {
		details["deletedSections"] = deletedSections
	}
	if detachedCollections > 0 {
		details["detachedCollections"] = detachedCollections
	}
	summary := auditActionVerb(action) + scopePrefix
	if isPublic && targetLabel != "" {
		summary += "「" + targetLabel + "」"
	}
	return auditEntry{
		Actor:         actor,
		Area:          auditAreaForOwner(owner, actor),
		Module:        "textbooks",
		Action:        action,
		TargetType:    "course",
		TargetID:      current.ID,
		TargetLabel:   targetLabel,
		Summary:       summary,
		ChangedFields: changedFields,
		Details:       details,
	}, true
}

// buildCourseSectionAuditEntry 构造册次变更审计记录；无实际变更时返回 ok=false。
func buildCourseSectionAuditEntry(actor auditActor, owner string, previous CourseSection, exists bool, current CourseSection, detachedCollections int) (auditEntry, bool) {
	isPublic := owner == "@public"
	safeFields := sectionPrivateSafeFields
	targetLabel := "个人册次"
	scopePrefix := "个人册次"
	if isPublic {
		safeFields = sectionPublicSafeFields
		targetLabel = truncateAuditText(current.Name, 80)
		scopePrefix = "公共册次"
	}
	var changedFields []string
	var changes map[string]auditFieldChange
	action := "update"
	if !exists {
		if current.Deleted {
			action = "delete"
		} else {
			action = "create"
		}
		changedFields, changes = createdAuditFields(current, auditIgnoreTransient, safeFields)
	} else {
		changedFields, changes = diffAuditStruct(previous, current, auditIgnoreTransient, safeFields)
		prevPub := previous.Published == nil || *previous.Published
		currPub := current.Published == nil || *current.Published
		if isPublic && prevPub != currPub {
			changes["published"] = auditFieldChange{From: prevPub, To: currPub}
			hasPub := false
			for _, f := range changedFields {
				if f == "published" {
					hasPub = true
					break
				}
			}
			if !hasPub {
				changedFields = append(changedFields, "published")
			}
		}
		if len(changedFields) == 0 && detachedCollections == 0 {
			return auditEntry{}, false
		}
		switch {
		case !previous.Deleted && current.Deleted:
			action = "delete"
		case previous.Deleted && !current.Deleted:
			action = "restore"
		case !previous.Archived && current.Archived:
			action = "archive"
		case previous.Archived && !current.Archived:
			action = "unarchive"
		case isPublic && !prevPub && currPub:
			action = "publish"
		case isPublic && prevPub && !currPub:
			action = "unpublish"
		default:
			action = "update"
		}
	}
	details := map[string]any{}
	if len(changes) > 0 {
		details["changes"] = changes
	}
	if detachedCollections > 0 {
		details["detachedCollections"] = detachedCollections
	}
	summary := auditActionVerb(action) + scopePrefix
	if isPublic && targetLabel != "" {
		summary += "「" + targetLabel + "」"
	}
	return auditEntry{
		Actor:         actor,
		Area:          auditAreaForOwner(owner, actor),
		Module:        "textbooks",
		Action:        action,
		TargetType:    "course_section",
		TargetID:      current.ID,
		TargetLabel:   targetLabel,
		Summary:       summary,
		ChangedFields: changedFields,
		Details:       details,
	}, true
}

func auditActionVerb(action string) string {
	switch action {
	case "create":
		return "新建"
	case "update":
		return "更新"
	case "delete":
		return "删除"
	case "restore":
		return "恢复"
	case "archive":
		return "归档"
	case "unarchive":
		return "取消归档"
	case "publish":
		return "发布"
	case "unpublish":
		return "取消发布"
	case "reorder":
		return "调整排序"
	case "assign":
		return "挂接卡片库到"
	case "remove":
		return "移出卡片库自"
	case "copy":
		return "复制"
	case "import":
		return "模板导入"
	case "backup_restore":
		return "备份恢复"
	case "withdraw":
		return "撤回"
	case "enable":
		return "启用"
	case "disable":
		return "停用"
	default:
		return "操作"
	}
}
