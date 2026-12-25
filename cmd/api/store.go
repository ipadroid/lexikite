package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Card struct {
	Deleted      bool     `json:"deleted,omitempty"`
	Restore      bool     `json:"restore,omitempty"`
	CollectionID string   `json:"collectionId,omitempty"`
	ID           string   `json:"id"`
	Word         string   `json:"word"`
	IPA          string   `json:"ipa"`
	Meaning      string   `json:"meaning"`
	Example      string   `json:"example"`
	Translation  string   `json:"translation"`
	Type         string   `json:"type"`
	Emoji        string   `json:"emoji"`
	SortOrder    int      `json:"sortOrder,omitempty"`
	Answers      []string `json:"answers"`
}
type Attempt struct {
	ID          string `json:"id"`
	CardID      string `json:"cardId"`
	LearnerID   string `json:"learnerId,omitempty"`
	Mode        string `json:"mode"`
	Answer      string `json:"answer"`
	Hint        bool   `json:"hint"`
	Revealed    bool   `json:"revealed"`
	Replays     int    `json:"replays"`
	DurationMS  int64  `json:"durationMs"`
	CreatedAt   string `json:"createdAt"`
	Result      string `json:"result"`
	RuleVersion int    `json:"ruleVersion"`
}
type store struct {
	*sql.DB
	writeMu sync.Mutex
	owner   string
	root    *store
	backup  *familyBackupService
	// R06 读池：仅 root 实例持有，只读连接（mode=ro + query_only）；scope 子实例继承同一指针。
	// 写池仍为内嵌 *sql.DB（SetMaxOpenConns(1) 不变），未迁移路径（同事务可能写）只走写池。
	readDB        *sql.DB
	sqliteReaders int
	// R13 第一步启动报告：迁移执行/跳过、回填计数、FK 门控结论（仅 root 实例有值）。
	migrations           migrationReport
	backfill             backfillReport
	foreignKeysEnabled   bool
	foreignKeyViolations int
	foreignKeyNote       string
}

// writerMutex 返回根 store 的共享写锁；无 root 的直接构造实例回退自身锁字段。
func (s *store) writerMutex() *sync.Mutex {
	if s.root != nil {
		return s.root.writerMutex()
	}
	return &s.writeMu
}

// sqliteReadersFromEnv 解析 WORDY_SQLITE_READERS：未设置/非法/负数回退默认 2，
// 0 表示关闭读池回退单连接（写池），大于 4 钳制为 4（每连接 cache 约 4MiB，上限防内存膨胀）。
func sqliteReadersFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("WORDY_SQLITE_READERS"))
	if raw == "" {
		return 2
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 2
	}
	if n > 4 {
		return 4
	}
	return n
}

// openReadPool 打开只读连接池。读者必须在写池完成初始化/迁移/回填/FK 门控之后才打开：
// mode=ro 要求数据库文件与 schema 已存在，且 WAL 的 -shm/-wal 已由写池建立。
// 每连接经 DSN _pragma 生效：busy_timeout(5000)、cache_size(-4096)（约 4MiB/连接）、
// foreign_keys(ON)、query_only(ON)；mode=ro 再加一层只读，双重拒绝写入。
// 读者本身不写，故 FK 强制对读者无写路径影响（仅保持 pragma 可观测一致，不改变 R13 门控结论：
// 门控仍只在写池单连接上由 applyForeignKeyGate 决定并执行）。
func openReadPool(filename string, n int) (*sql.DB, error) {
	if n <= 0 || filename == "" || filename == ":memory:" {
		return nil, nil
	}
	abs, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "cache_size(-4096)")
	q.Add("_pragma", "query_only(ON)")
	// SQLite file URIs use forward slashes and /C:/... for Windows drive paths.
	uriPath := filepath.ToSlash(abs)
	if filepath.VolumeName(abs) != "" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(n)
	db.SetMaxIdleConns(n)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// reader 返回只读池；未启用读池（WORDY_SQLITE_READERS=0）或直接构造的 store 回退写池。
// scope 子实例已继承 readDB；root 指针兜底保证子实例构造路径不丢失。
func (s *store) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	if s.root != nil && s.root.readDB != nil {
		return s.root.readDB
	}
	return s.DB
}

// Close 关闭读池与写池（先读者后写池，读者先释放其 WAL 读连接）。仅 root（或无 root 的
// 直接构造实例）关闭底层连接；scope 子实例共享池，调用 Close 为 no-op，防误关共享连接。
func (s *store) Close() error {
	if s.root != nil {
		return nil
	}
	var readErr error
	if s.readDB != nil {
		readErr = s.readDB.Close()
		s.readDB = nil
	}
	var writeErr error
	if s.DB != nil {
		writeErr = s.DB.Close()
	}
	return errors.Join(readErr, writeErr)
}

var seedCards = []Card{
	{ID: "apple", Word: "apple", IPA: "/ˈæp.əl/", Meaning: "苹果", Example: "I eat an apple every day.", Translation: "我每天吃一个苹果。", Type: "word", Emoji: "🍎"},
	{ID: "sunny", Word: "sunny", IPA: "/ˈsʌn.i/", Meaning: "晴朗的", Example: "It is a sunny day.", Translation: "今天是晴天。", Type: "word", Emoji: "☀️"},
	{ID: "little", Word: "little", IPA: "/ˈlɪt.əl/", Meaning: "小的；年幼的", Example: "The little bird can fly.", Translation: "小鸟会飞。", Type: "word", Emoji: "🐣"},
	{ID: "happy", Word: "happy", IPA: "/ˈhæp.i/", Meaning: "开心的", Example: "I am happy to see you.", Translation: "见到你我很开心。", Type: "word", Emoji: "😊"},
	{ID: "butterfly", Word: "butterfly", IPA: "/ˈbʌt.ə.flaɪ/", Meaning: "蝴蝶", Example: "A butterfly is on the flower.", Translation: "一只蝴蝶停在花上。", Type: "word", Emoji: "🦋"},
	{ID: "sentence-apple", Word: "I eat an apple every day.", Meaning: "我每天吃一个苹果。", Type: "sentence", Emoji: "💬", Answers: []string{"Every day, I eat an apple."}},
}

func openStore(filename string) (*store, error) {
	file, err := os.OpenFile(filename, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = file.Chmod(0600)
	file.Close()
	if err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Chmod(filename+suffix, 0600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	database, err := sql.Open("sqlite", filename)
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(1)
	_, err = database.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS collections(id TEXT PRIMARY KEY, body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS cards(id TEXT PRIMARY KEY, body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS attempts(id TEXT PRIMARY KEY, body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS media_batches(id TEXT PRIMARY KEY, body TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS media(id TEXT PRIMARY KEY, body TEXT NOT NULL);`)
	if err != nil {
		database.Close()
		return nil, err
	}
	result := &store{DB: database}
	if err := result.initAccounts(); err != nil {
		database.Close()
		return nil, err
	}
	for _, card := range seedCards {
		body, _ := json.Marshal(card)
		if _, err = database.Exec("INSERT OR IGNORE INTO cards(id,body) VALUES(?,?)", card.ID, string(body)); err != nil {
			database.Close()
			return nil, err
		}
	}
	// R13：基线初始化之后、返回可用 store 之前单连接串行执行版本化迁移与 attempts 回填。
	// 任一步失败关闭数据库并返回错误，上层 runServer 据此拒绝就绪（不 log.Fatal 跳过关闭）。
	if result.migrations, err = runMigrations(context.Background(), database); err != nil {
		database.Close()
		return nil, err
	}
	if result.backfill, err = backfillAttemptsV2(context.Background(), database, 500); err != nil {
		database.Close()
		return nil, err
	}
	if err = result.applyForeignKeyGate(context.Background()); err != nil {
		database.Close()
		return nil, err
	}
	// 小尾巴二：同步日志保留清理在迁移/回填/FK 门控之后、读池打开之前执行
	//（仍走写池单连接，小批独立事务；清理失败拒绝就绪，与迁移/回填同口径）。
	if _, _, err = cleanupExpiredSyncLogs(context.Background(), database, syncRetentionDaysFromEnv(), time.Now().UTC(), 500); err != nil {
		database.Close()
		return nil, fmt.Errorf("cleanup expired sync logs: %w", err)
	}
	// R06 读池在迁移/回填/FK 门控全部完成后才打开（顺序论证）：读者以 mode=ro 打开，
	// 看到的是门控后最终 schema；迁移中打开会读到半成品 schema 或因文件缺失失败，
	// 且回填/门控的写事务会与读者快照语义纠缠。门控结论只落在写池单连接上，读者不写不影响它。
	result.sqliteReaders = sqliteReadersFromEnv()
	if result.sqliteReaders > 0 {
		readDB, err := openReadPool(filename, result.sqliteReaders)
		if err != nil {
			database.Close()
			return nil, fmt.Errorf("open sqlite read pool: %w", err)
		}
		result.readDB = readDB
	}
	return result, nil
}
func (database *store) get(table, id string, value any) error {
	var body string
	if database.owner != "" {
		if err := database.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind=? AND id=?", database.owner, table, id).Scan(&body); err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), value)
	}
	if err := database.QueryRow("SELECT body FROM "+table+" WHERE id=?", id).Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}
func (database *store) put(table, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if database.owner != "" {
		// R13 v2：增量同步 kind 的直写经事务与变更日志同事务落库；其余 kind 保持单条 Exec。
		if isSyncV2Kind(table) {
			tx, err := database.BeginTx(context.Background(), nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", database.owner, table, id, string(body)); err != nil {
				return err
			}
			if _, _, err := recordSyncChangeTx(context.Background(), tx, database.owner, table, id, body, ""); err != nil {
				return err
			}
			return tx.Commit()
		}
		_, err = database.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", database.owner, table, id, string(body))
		return err
	}
	_, err = database.Exec("INSERT INTO "+table+"(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", id, string(body))
	return err
}
func (database *store) putTx(tx *sql.Tx, table, id string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if database.owner != "" {
		if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?) ON CONFLICT(owner,kind,id) DO UPDATE SET body=excluded.body", database.owner, table, id, string(body)); err != nil {
			return err
		}
		// R13 v2：与业务行同事务递增版本并追加 sync_changes（非同步 kind 由 helper 过滤）。
		_, _, err := recordSyncChangeTx(context.Background(), tx, database.owner, table, id, body, "")
		return err
	}
	_, err = tx.Exec("INSERT INTO "+table+"(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", id, string(body))
	return err
}
func (database *store) list(table string) ([]json.RawMessage, error) {
	return database.listWith(context.Background(), database.DB, table)
}

// listRead 为确定只读路径的 Context 变体（走读池）；不全局替换 list——
// 写锁内或同事务需要读己所写的调用点继续用 list/写池版本。
func (database *store) listRead(ctx context.Context, table string) ([]json.RawMessage, error) {
	return database.listWith(ctx, database.reader(), table)
}

func (database *store) listWith(ctx context.Context, querier *sql.DB, table string) ([]json.RawMessage, error) {
	var rows *sql.Rows
	var err error
	if database.owner != "" {
		rows, err = querier.QueryContext(ctx, "SELECT body FROM user_records WHERE owner=? AND kind=? ORDER BY rowid", database.owner, table)
	} else {
		rows, err = querier.QueryContext(ctx, "SELECT body FROM "+table+" ORDER BY rowid")
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []json.RawMessage{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		values = append(values, json.RawMessage(body))
	}
	return values, rows.Err()
}

// getRead 为确定只读路径的 get Context 变体（走读池）。
func (database *store) getRead(ctx context.Context, table, id string, value any) error {
	var body string
	if database.owner != "" {
		if err := database.reader().QueryRowContext(ctx, "SELECT body FROM user_records WHERE owner=? AND kind=? AND id=?", database.owner, table, id).Scan(&body); err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), value)
	}
	if err := database.reader().QueryRowContext(ctx, "SELECT body FROM "+table+" WHERE id=?", id).Scan(&body); err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), value)
}
func validateCard(card *Card) error {
	card.Word = strings.TrimSpace(card.Word)
	card.Meaning = strings.TrimSpace(card.Meaning)
	if card.ID == "" || len(card.ID) > 100 || len(card.CollectionID) > 100 || card.SortOrder < 0 || len([]rune(card.IPA)) > 300 || len([]rune(card.Emoji)) > 64 || card.Word == "" || len([]rune(card.Word)) > 300 || card.Meaning == "" || len(card.Meaning) > 1000 || len([]rune(card.Example)) > 300 || len(card.Translation) > 1000 || len(card.Answers) > 20 {
		return errors.New("请填写英文和中文，英文不超过 300 字符")
	}
	if card.Type != "word" && card.Type != "sentence" {
		return errors.New("卡片类型无效")
	}
	for _, answer := range card.Answers {
		if len([]rune(answer)) > 300 {
			return errors.New("参考答案过长")
		}
	}
	return nil
}
func validateAttempt(attempt Attempt) error {
	if attempt.ID == "" || len(attempt.ID) > 100 || attempt.CardID == "" || len(attempt.CardID) > 100 || len(attempt.LearnerID) > 100 || len(attempt.Answer) > 2000 || attempt.DurationMS < 0 || attempt.Replays < 0 {
		return errors.New("答题记录无效")
	}
	switch attempt.Mode {
	case "translate", "en-to-zh", "dictation", "cloze", "order", "word-order":
	default:
		return errors.New("题型无效")
	}
	timestamp, err := time.Parse(time.RFC3339Nano, attempt.CreatedAt)
	if err != nil || timestamp.After(time.Now().Add(5*time.Minute)) {
		return errors.New("答题时间无效")
	}
	return nil
}

type rejectedAttempt struct{ error }

func (e rejectedAttempt) Unwrap() error { return e.error }

func (database *store) saveAttempt(attempt Attempt) (Attempt, error) {
	database.writerMutex().Lock()
	defer database.writerMutex().Unlock()
	var previous Attempt
	if err := database.get("attempts", attempt.ID, &previous); err == nil {
		return previous, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return attempt, err
	}
	if err := validateAttempt(attempt); err != nil {
		return attempt, rejectedAttempt{err}
	}
	var card Card
	if err := database.get("cards", attempt.CardID, &card); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return attempt, rejectedAttempt{errors.New("卡片不存在")}
		}
		return attempt, err
	}
	if err := validateAttemptCard(card, attempt); err != nil {
		return attempt, rejectedAttempt{err}
	}
	// 服务端权威判分：客户端提交的 result 不作数，按版本重新判分。
	// 未填版本（0）为新作答，默认当前 V2；显式 1/2 按其版本（旧离线 pending 的 V1 不重判为 V2）；未知版本拒绝。
	version, err := normalizeGradingRuleVersion(attempt.RuleVersion)
	if err != nil {
		return attempt, rejectedAttempt{err}
	}
	result, err := gradeVersion(card, attempt, version)
	if err != nil {
		return attempt, rejectedAttempt{err}
	}
	attempt.Result = result
	attempt.RuleVersion = version
	// R13 双写：旧表与 attempts_v2 同事务写入；任一侧失败整笔回滚，不留半写。
	// 前置已存检查保留 R01 离线重试口径（同 ID 重试返回原记录、不重判）；统一入口的冲突在双侧分叉时仍拒绝。
	tx, err := database.BeginTx(context.Background(), nil)
	if err != nil {
		return attempt, err
	}
	defer tx.Rollback()
	saved, _, err := insertAttemptTx(context.Background(), tx, database.owner, attempt)
	if err != nil {
		if errors.Is(err, errAttemptLearnerNotFound) {
			return attempt, rejectedAttempt{err}
		}
		return attempt, err
	}
	if err := tx.Commit(); err != nil {
		return attempt, err
	}
	return saved, nil
}
func (database *store) routes(mux *http.ServeMux) {
	database.syncV2Routes(mux)
	mux.HandleFunc("GET /api/sync-revision", func(w http.ResponseWriter, r *http.Request) {
		var revision int64
		owner := database.forRequest(r).owner
		// 纯只读 SELECT，迁移读池（请求 Context）。
		if err := database.reader().QueryRowContext(r.Context(), "SELECT revision FROM sync_revisions WHERE owner=?", owner).Scan(&revision); err != nil && !errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "无法读取同步版本", 500)
			return
		}
		writeJSON(w, 200, map[string]int64{"revision": revision})
	})
	for _, name := range []string{"cards", "collections"} {
		table := name
		mux.HandleFunc("GET /api/"+table, func(writer http.ResponseWriter, request *http.Request) {
			database := database.forRequest(request)
			values, err := database.listRead(request.Context(), table)
			if err != nil {
				http.Error(writer, "读取失败", 500)
				return
			}
			writeJSON(writer, 200, values)
		})
	}
	mux.HandleFunc("GET /api/attempts", func(writer http.ResponseWriter, request *http.Request) {
		scoped := database.forRequest(request)
		values, err := scoped.listRead(request.Context(), "attempts")
		if err != nil {
			http.Error(writer, "读取失败", 500)
			return
		}
		u := currentUser(request)
		if u == nil {
			writeJSON(writer, 200, values)
			return
		}
		targetLearnerID := strings.TrimSpace(request.URL.Query().Get("learnerId"))
		if targetLearnerID != "" {
			if normalizeSessionMode(u.SessionMode) == sessionModeStudent {
				active, err := scoped.resolveActiveLearner(u)
				if err != nil {
					http.Error(writer, "读取失败", 500)
					return
				}
				if targetLearnerID != active.ID {
					http.Error(writer, "学生模式仅可查看当前学习档案的答题记录", 403)
					return
				}
			}
			if _, found, err := scoped.rootStore().getLearnerContext(request.Context(), u.ID, targetLearnerID); err != nil {
				http.Error(writer, "读取失败", 500)
				return
			} else if !found {
				http.Error(writer, "学习档案不存在", 404)
				return
			}
		} else {
			active, err := scoped.resolveActiveLearner(u)
			if err != nil {
				http.Error(writer, "读取失败", 500)
				return
			}
			targetLearnerID = active.ID
		}
		if scoped.owner == "" {
			// 无租户旧全局路径无 v2 归属键，保留旧表过滤口径。
			defaultID, err := scoped.defaultLearnerID(u.ID)
			if err != nil {
				http.Error(writer, "读取失败", 500)
				return
			}
			filtered := []json.RawMessage{}
			for _, raw := range values {
				var attempt Attempt
				if json.Unmarshal(raw, &attempt) != nil {
					continue
				}
				if attempt.LearnerID == targetLearnerID || (attempt.LearnerID == "" && targetLearnerID == defaultID) {
					filtered = append(filtered, raw)
				}
			}
			writeJSON(writer, 200, filtered)
			return
		}
		// R13 第二步：GET attempts 切换到 attempts_v2 为主读取（空归属按默认档案口径并入去重；
		// 两表分叉时整请求回退旧表口径见 loadLearnerAttempts）。空 learnerId 兼容行返回解析后的默认档案 ID，与历史过滤口径一致且不改 DB 历史。
		// loadLearnerAttemptsLenient 全为 SELECT，该读事务迁移读池（ReadOnly 快照）；此前的
		// resolveActiveLearner 可能补建默认档案，仍走写池且已在事务前提交，不与本读事务混池。
		tx, err := scoped.reader().BeginTx(request.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			http.Error(writer, "读取失败", 500)
			return
		}
		defer tx.Rollback()
		attempts, err := loadLearnerAttemptsLenient(tx, scoped.owner, targetLearnerID, nil)
		if err != nil {
			http.Error(writer, "读取失败", 500)
			return
		}
		if err := tx.Commit(); err != nil {
			http.Error(writer, "读取失败", 500)
			return
		}
		if attempts == nil {
			attempts = []Attempt{}
		}
		writeJSON(writer, 200, attempts)
	})
	mux.HandleFunc("POST /api/cards", func(writer http.ResponseWriter, request *http.Request) {
		database := database.forRequest(request)
		var card Card
		if readJSON(writer, request, &card) != nil {
			http.Error(writer, "无效数据", 400)
			return
		}
		if err := validateCard(&card); err != nil {
			http.Error(writer, err.Error(), 400)
			return
		}
		database.writerMutex().Lock()
		defer database.writerMutex().Unlock()
		var previous Card
		previousExists := database.get("cards", card.ID, &previous) == nil
		if previousExists && previous.Deleted && !card.Deleted && !card.Restore {
			writeJSON(writer, 200, previous)
			return
		}
		card.Restore = false
		if card.CollectionID != "" {
			var collection Collection
			if database.get("collections", card.CollectionID, &collection) != nil || collection.Archived {
				http.Error(writer, "卡片库不存在或已归档", 400)
				return
			}
			if collection.Deleted {
				card.CollectionID = ""
			}
		}
		tx, err := database.Begin()
		if err != nil {
			http.Error(writer, "保存失败", 500)
			return
		}
		defer tx.Rollback()
		if err := database.putTx(tx, "cards", card.ID, card); err != nil {
			http.Error(writer, "保存失败", 500)
			return
		}
		if actor, ok := auditActorFromRequest(request); ok {
			if entry, changed := buildCardAuditEntry(actor, database.owner, previous, previousExists, card); changed {
				if err := insertAuditLogTx(tx, entry); err != nil {
					http.Error(writer, "保存失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(writer, "保存失败", 500)
			return
		}
		writeJSON(writer, 201, card)
	})
	mux.HandleFunc("POST /api/attempts", func(writer http.ResponseWriter, request *http.Request) {
		scoped := database.forRequest(request)
		var attempt Attempt
		if readJSON(writer, request, &attempt) != nil {
			http.Error(writer, "无效数据", 400)
			return
		}
		if u := currentUser(request); u != nil {
			attempt.LearnerID = strings.TrimSpace(attempt.LearnerID)
			if attempt.LearnerID != "" {
				// 校验待同步或提交的 learnerId 属于当前家庭，允许跨档案切换后的离线同步归原档案。
				if _, found, err := scoped.rootStore().getLearner(u.ID, attempt.LearnerID); err != nil {
					http.Error(writer, "答题记录暂时无法保存", 500)
					return
				} else if !found {
					http.Error(writer, "学习档案不存在", 400)
					return
				}
			} else {
				active, err := scoped.resolveActiveLearner(u)
				if err != nil {
					http.Error(writer, "答题记录暂时无法保存", 500)
					return
				}
				attempt.LearnerID = active.ID
			}
		}
		saved, err := scoped.saveAttempt(attempt)
		if err != nil {
			if errors.Is(err, errAttemptConflict) {
				http.Error(writer, "答题记录冲突：该记录已存在不同内容", http.StatusConflict)
				return
			}
			var rejected rejectedAttempt
			if errors.As(err, &rejected) {
				status := 400
				if errors.Is(err, errUnknownGradingRuleVersion) {
					status = 422
				}
				http.Error(writer, rejected.Error(), status)
			} else {
				http.Error(writer, "答题记录暂时无法保存", 500)
			}
			return
		}
		writeJSON(writer, 200, saved)
	})
	mux.HandleFunc("GET /api/backup", func(writer http.ResponseWriter, request *http.Request) {
		database := database.forRequest(request)
		// v1 备份为顺序纯读（无事务），迁移读池；完整一致性快照以 v2 导出读事务为准。
		cards, cardErr := database.listRead(request.Context(), "cards")
		collections, collectionErr := database.listRead(request.Context(), "collections")
		attempts, attemptErr := database.listRead(request.Context(), "attempts")
		courses, courseErr := database.listUserRecordsContext(request.Context(), "courses")
		courseSections, sectionErr := database.listUserRecordsContext(request.Context(), "course_sections")
		if cardErr != nil || attemptErr != nil || collectionErr != nil || courseErr != nil || sectionErr != nil {
			http.Error(writer, "备份失败", 500)
			return
		}
		writer.Header().Set("Content-Disposition", "attachment; filename=wordy-backup.json")
		body, err := json.Marshal(map[string]any{
			"version":        1,
			"courses":        courses,
			"courseSections": courseSections,
			"cards":          cards,
			"attempts":       attempts,
			"collections":    collections,
		})
		if err != nil {
			http.Error(writer, "备份失败", 500)
			return
		}
		if len(body) > backupLimit {
			http.Error(writer, "备份超过 64 MiB，请备份本机数据目录", http.StatusRequestEntityTooLarge)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(body)
	})
	mux.HandleFunc("POST /api/restore", func(writer http.ResponseWriter, request *http.Request) {
		database.forRequest(request).restoreUser(writer, request)
	})
}

var sortableWord = regexp.MustCompile(`^[A-Za-z]{2,40}$`)

func validateAttemptCard(card Card, attempt Attempt) error {
	if attempt.Mode == "word-order" && (card.Type != "word" || !sortableWord.MatchString(card.Word)) {
		return errors.New("单词排序仅支持2至40个英文字母的单词")
	}
	if attempt.Mode == "en-to-zh" && normalizeChineseAnswer(card.Meaning) == "" {
		return errors.New("卡片缺少可用于英译中的中文释义")
	}
	return nil
}
