package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newLearnerTestServer(t *testing.T) (*httptest.Server, *store, *authService) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(filepath.Join(dir, "wordy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	media := newMediaService(db, dir, "http://127.0.0.1:1", "go")
	mux := http.NewServeMux()
	privateMux := http.NewServeMux()
	auth := newAuth(db)
	auth.routes(mux)
	auth.libraryRoutes(privateMux)
	auth.learnerRoutes(privateMux)
	auth.collectionExportRoutes(privateMux)
	auth.importRoutes(privateMux, nil)
	db.routes(privateMux)
	db.collectionRoutes(privateMux)
	db.practiceRoutes(privateMux)
	media.routes(privateMux)
	mux.Handle("/api/", auth.require(privateMux))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, db, auth
}

func registerFamily(t *testing.T, server *httptest.Server, auth *authService, username, password, displayName string) (*http.Client, User) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	captchaID, ok := auth.captchas.issue(captchaBinding("register", "127.0.0.1"), "ABCD", time.Now(), captchaLifetime, 1)
	if !ok {
		t.Fatal("failed to issue test captcha")
	}
	res := mustDoJSON(t, client, "POST", server.URL+"/api/auth/register", map[string]string{
		"username":    username,
		"password":    password,
		"displayName": displayName,
		"email":       username + "@example.test",
		"captchaId":   captchaID,
		"captchaCode": "ABCD",
	})
	defer res.Body.Close()
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("register %s failed: %d %s", username, res.StatusCode, string(body))
	}
	var u User
	if err := json.NewDecoder(res.Body).Decode(&u); err != nil {
		t.Fatal(err)
	}
	return client, u
}

func testWAVBytes() []byte {
	// 最小合法 16-bit PCM 单声道 WAV 头 + 4 字节静音样本
	return []byte{
		'R', 'I', 'F', 'F', 40, 0, 0, 0, 'W', 'A', 'V', 'E',
		'f', 'm', 't', ' ', 16, 0, 0, 0, 1, 0, 1, 0, 0x40, 0x1f, 0, 0, 0x80, 0x3e, 0, 0, 2, 0, 16, 0,
		'd', 'a', 't', 'a', 4, 0, 0, 0, 0, 0, 0, 0,
	}
}

func mustDoJSON(t *testing.T, client *http.Client, method, url string, payload any) *http.Response {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestLearnersCRUDAndArchiveRules(t *testing.T) {
	server, _, auth := newLearnerTestServer(t)
	familyA, _ := registerFamily(t, server, auth, "family_a", "Pass123456!", "张家")
	familyB, _ := registerFamily(t, server, auth, "family_b", "Pass123456!", "李家")

	// 1. 自动拥有初始学习档案
	res, err := familyA.Get(server.URL + "/api/learners")
	if err != nil {
		t.Fatal(err)
	}
	var listResp struct {
		Learners        []Learner `json:"learners"`
		ActiveLearnerID string    `json:"activeLearnerId"`
		SessionMode     string    `json:"sessionMode"`
	}
	if err := json.NewDecoder(res.Body).Decode(&listResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(listResp.Learners) != 1 || listResp.ActiveLearnerID != listResp.Learners[0].ID || listResp.SessionMode != "parent" {
		t.Fatalf("unexpected initial learners state: %+v", listResp)
	}
	defaultLearner := listResp.Learners[0]

	// 2. 不能归档最后一个未归档档案
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/learners/"+defaultLearner.ID+"/archive", map[string]bool{"archived": true})
	if res.StatusCode != 400 {
		t.Fatalf("expected 400 archiving last learner, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 3. 创建第二个学习档案并更新
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/learners", map[string]string{
		"name":          "小明",
		"avatarOrColor": "#10b981",
		"roleType":      "child",
	})
	if res.StatusCode != 201 {
		t.Fatalf("create learner failed: %d", res.StatusCode)
	}
	var child Learner
	if err := json.NewDecoder(res.Body).Decode(&child); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	res = mustDoJSON(t, familyA, "PATCH", server.URL+"/api/learners/"+child.ID, map[string]any{
		"name":          "小明同学",
		"avatarOrColor": "#f59e0b",
	})
	if res.StatusCode != 200 {
		t.Fatalf("update learner failed: %d", res.StatusCode)
	}
	var updated Learner
	_ = json.NewDecoder(res.Body).Decode(&updated)
	res.Body.Close()
	if updated.Name != "小明同学" || updated.AvatarOrColor != "#f59e0b" {
		t.Fatalf("unexpected updated learner: %+v", updated)
	}

	// 4. 跨家庭不能操作家庭 A 的档案
	res = mustDoJSON(t, familyB, "PATCH", server.URL+"/api/learners/"+child.ID, map[string]any{"name": "越权修改"})
	if res.StatusCode != 404 {
		t.Fatalf("expected 404 cross-family update, got %d", res.StatusCode)
	}
	res.Body.Close()
	res = mustDoJSON(t, familyB, "POST", server.URL+"/api/session/learner", map[string]string{"learnerId": child.ID, "mode": "student"})
	if res.StatusCode != 404 {
		t.Fatalf("expected 404 cross-family switch, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 5. 切换到 child 后归档 child，应自动回退到 defaultLearner
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/session/learner", map[string]string{"learnerId": child.ID})
	if res.StatusCode != 200 {
		t.Fatalf("switch learner failed: %d", res.StatusCode)
	}
	res.Body.Close()
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/learners/"+child.ID+"/archive", map[string]bool{"archived": true})
	if res.StatusCode != 200 {
		t.Fatalf("archive learner failed: %d", res.StatusCode)
	}
	res.Body.Close()

	res, _ = familyA.Get(server.URL + "/api/auth/me")
	var me User
	_ = json.NewDecoder(res.Body).Decode(&me)
	res.Body.Close()
	if me.ActiveLearnerID != defaultLearner.ID {
		t.Fatalf("expected active learner fallback to %s, got %s", defaultLearner.ID, me.ActiveLearnerID)
	}
}

func TestStudentModeBoundariesAndParentUnlock(t *testing.T) {
	server, _, auth := newLearnerTestServer(t)
	client, _ := registerFamily(t, server, auth, "parent_guard", "ParentPass99!", "家长账号")

	// 家长模式下先准备一张卡片和一个卡片库
	res := mustDoJSON(t, client, "POST", server.URL+"/api/collections", Collection{ID: "col-1", Name: "Unit 1"})
	if res.StatusCode != 200 {
		t.Fatalf("create collection failed: %d", res.StatusCode)
	}
	res.Body.Close()
	res = mustDoJSON(t, client, "POST", server.URL+"/api/cards", Card{
		ID: "card-1", CollectionID: "col-1", Word: "apple", Meaning: "苹果", Type: "word", Emoji: "🍎",
	})
	if res.StatusCode != 201 {
		t.Fatalf("create card failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 创建孩子档案并进入学生模式（无需密码）
	res = mustDoJSON(t, client, "POST", server.URL+"/api/learners", map[string]string{"name": "乐乐", "roleType": "child"})
	var child Learner
	_ = json.NewDecoder(res.Body).Decode(&child)
	res.Body.Close()

	res = mustDoJSON(t, client, "POST", server.URL+"/api/session/learner", map[string]string{
		"learnerId": child.ID,
		"mode":      "student",
	})
	if res.StatusCode != 200 {
		t.Fatalf("enter student mode failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 学生模式下：所有家长管理写操作与敏感操作均返回 403
	blocked := []struct {
		method string
		path   string
		body   any
	}{
		{"POST", "/api/cards", Card{ID: "card-2", Word: "banana", Meaning: "香蕉", Type: "word"}},
		{"POST", "/api/collections", Collection{ID: "col-2", Name: "Unit 2"}},
		{"POST", "/api/courses", map[string]string{"id": "course-1", "name": "教材"}},
		{"POST", "/api/learners", map[string]string{"name": "新档案"}},
		{"PATCH", "/api/learners/" + child.ID, map[string]string{"name": "改名"}},
		{"POST", "/api/learners/" + child.ID + "/archive", map[string]bool{"archived": true}},
		{"GET", "/api/backup", nil},
		{"POST", "/api/restore", map[string]any{"version": 1}},
		{"GET", "/api/collections/col-1/export", nil},
		{"POST", "/api/import/preview", map[string]any{}},
		{"POST", "/api/public/collections/system-starter/copy", map[string]string{"requestId": "req-12345678"}},
		{"POST", "/api/media/upload", map[string]any{}},
		{"POST", "/api/session/learner", map[string]string{"learnerId": child.ID, "mode": "parent"}},
	}
	for _, tc := range blocked {
		r := mustDoJSON(t, client, tc.method, server.URL+tc.path, tc.body)
		r.Body.Close()
		if r.StatusCode != 403 {
			t.Errorf("student mode %s %s expected 403, got %d", tc.method, tc.path, r.StatusCode)
		}
	}

	// 学生模式下：保留学习读取与提交作答权限
	res, _ = client.Get(server.URL + "/api/cards")
	if res.StatusCode != 200 {
		t.Fatalf("student mode GET /api/cards expected 200, got %d", res.StatusCode)
	}
	res.Body.Close()

	res = mustDoJSON(t, client, "POST", server.URL+"/api/attempts", Attempt{
		ID: "att-student-1", CardID: "card-1", Mode: "translate", Answer: "apple",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("student mode POST /api/attempts expected 200, got %d: %s", res.StatusCode, string(body))
	}
	res.Body.Close()

	// 错误密码解锁返回 401，仍保持学生模式
	res = mustDoJSON(t, client, "POST", server.URL+"/api/session/unlock", map[string]string{"password": "WrongPassword!"})
	if res.StatusCode != 401 {
		t.Fatalf("wrong password unlock expected 401, got %d", res.StatusCode)
	}
	res.Body.Close()

	res = mustDoJSON(t, client, "POST", server.URL+"/api/cards", Card{ID: "card-2", Word: "banana", Meaning: "香蕉", Type: "word"})
	if res.StatusCode != 403 {
		t.Fatalf("still student mode expected 403, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 正确密码解锁切回家长模式，管理写操作恢复
	res = mustDoJSON(t, client, "POST", server.URL+"/api/session/unlock", map[string]string{"password": "ParentPass99!"})
	if res.StatusCode != 200 {
		t.Fatalf("valid password unlock expected 200, got %d", res.StatusCode)
	}
	res.Body.Close()

	res = mustDoJSON(t, client, "POST", server.URL+"/api/cards", Card{ID: "card-2", Word: "banana", Meaning: "香蕉", Type: "word"})
	if res.StatusCode != 201 {
		t.Fatalf("parent mode POST /api/cards expected 201, got %d", res.StatusCode)
	}
	res.Body.Close()
}

func TestLearnerAttemptAndPracticeIsolation(t *testing.T) {
	server, _, auth := newLearnerTestServer(t)
	familyA, _ := registerFamily(t, server, auth, "iso_family_a", "Pass123456!", "家庭A")
	familyB, _ := registerFamily(t, server, auth, "iso_family_b", "Pass123456!", "家庭B")

	// 准备家庭 A 的卡片库与卡片
	mustDoJSON(t, familyA, "POST", server.URL+"/api/collections", Collection{ID: "col-iso", Name: "Unit Iso"}).Body.Close()
	mustDoJSON(t, familyA, "POST", server.URL+"/api/cards", Card{
		ID: "card-iso-1", CollectionID: "col-iso", Word: "apple", Meaning: "苹果", Type: "word", Emoji: "🍎",
	}).Body.Close()

	// 获取档案 A（默认档案）并创建档案 B
	res, _ := familyA.Get(server.URL + "/api/learners")
	var listA struct {
		Learners []Learner `json:"learners"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listA)
	res.Body.Close()
	learnerA := listA.Learners[0]

	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/learners", map[string]string{"name": "二宝", "roleType": "child"})
	var learnerB Learner
	_ = json.NewDecoder(res.Body).Decode(&learnerB)
	res.Body.Close()

	// 获取家庭 B 的档案 ID（用于越权测试）
	res, _ = familyB.Get(server.URL + "/api/learners")
	var listB struct {
		Learners []Learner `json:"learners"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listB)
	res.Body.Close()
	otherFamilyLearner := listB.Learners[0]

	// 1. 档案 A 提交作答
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/attempts", Attempt{
		ID: "att-a-1", CardID: "card-iso-1", Mode: "translate", Answer: "apple",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if res.StatusCode != 200 {
		t.Fatalf("attempt A failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 2. 档案 A 组卷并开始练习
	practiceCfg := map[string]any{
		"title":        "档案A练习",
		"collectionId": "col-iso",
		"scope":        "all",
		"selection":    "random",
		"counts":       map[string]int{"translate": 1},
	}
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/practice-papers/preview", practiceCfg)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("preview practice failed: %d %s", res.StatusCode, string(body))
	}
	var preview struct {
		PreviewHash string `json:"previewHash"`
		Questions   []struct {
			CardID string `json:"cardId"`
			Mode   string `json:"mode"`
		} `json:"questions"`
	}
	_ = json.NewDecoder(res.Body).Decode(&preview)
	res.Body.Close()

	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/practice-papers", map[string]any{
		"requestId":   "run-learner-a-001",
		"previewHash": preview.PreviewHash,
		"config":      practiceCfg,
		"questions":   preview.Questions,
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create practice failed: %d %s", res.StatusCode, string(body))
	}
	res.Body.Close()

	// 3. 切换到档案 B
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/session/learner", map[string]string{
		"learnerId": learnerB.ID,
		"mode":      "student",
	})
	if res.StatusCode != 200 {
		t.Fatalf("switch to learnerB failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 档案 B 看不到档案 A 的作答与练习
	res, _ = familyA.Get(server.URL + "/api/attempts")
	var attemptsB []Attempt
	_ = json.NewDecoder(res.Body).Decode(&attemptsB)
	res.Body.Close()
	if len(attemptsB) != 0 {
		t.Fatalf("expected 0 attempts for learnerB, got %d", len(attemptsB))
	}

	res, _ = familyA.Get(server.URL + "/api/practice-runs")
	var runsB struct {
		Items []practiceRunSummary `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&runsB)
	res.Body.Close()
	if len(runsB.Items) != 0 {
		t.Fatalf("expected 0 practice runs for learnerB, got %d", len(runsB.Items))
	}

	res, _ = familyA.Get(server.URL + "/api/practice-runs/run-learner-a-001")
	if res.StatusCode != 404 {
		t.Fatalf("learnerB accessing learnerA run expected 404, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 4. 断网待同步归原档案：当前激活档案 B，提交携带 learnerId=learnerA.ID 的离线作答
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/attempts", Attempt{
		ID: "att-a-offline", CardID: "card-iso-1", LearnerID: learnerA.ID, Mode: "translate", Answer: "apple",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("offline sync attempt for learnerA failed: %d %s", res.StatusCode, string(body))
	}
	var savedOffline Attempt
	_ = json.NewDecoder(res.Body).Decode(&savedOffline)
	res.Body.Close()
	if savedOffline.LearnerID != learnerA.ID {
		t.Fatalf("expected offline attempt to keep learnerA=%s, got %s", learnerA.ID, savedOffline.LearnerID)
	}

	// 拒绝跨家庭的 learnerId
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/attempts", Attempt{
		ID: "att-cross-family", CardID: "card-iso-1", LearnerID: otherFamilyLearner.ID, Mode: "translate", Answer: "apple",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if res.StatusCode != 400 {
		t.Fatalf("expected 400 for cross-family learnerId, got %d", res.StatusCode)
	}
	res.Body.Close()

	// 档案 B 依然看不到归属档案 A 的离线作答
	res, _ = familyA.Get(server.URL + "/api/attempts")
	_ = json.NewDecoder(res.Body).Decode(&attemptsB)
	res.Body.Close()
	if len(attemptsB) != 0 {
		t.Fatalf("learnerB should still have 0 attempts, got %d", len(attemptsB))
	}

	// 切回档案 A 可看到全部两条作答
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/session/learner", map[string]string{"learnerId": learnerA.ID})
	res.Body.Close()
	res, _ = familyA.Get(server.URL + "/api/attempts")
	var attemptsA []Attempt
	_ = json.NewDecoder(res.Body).Decode(&attemptsA)
	res.Body.Close()
	if len(attemptsA) != 2 {
		t.Fatalf("expected 2 attempts for learnerA, got %d", len(attemptsA))
	}
}

func TestFamilyPrivateAudioSharedAcrossLearnersAndIsolatedAcrossFamilies(t *testing.T) {
	server, _, auth := newLearnerTestServer(t)
	familyA, _ := registerFamily(t, server, auth, "audio_family_a", "Pass123456!", "音频家庭A")
	familyB, _ := registerFamily(t, server, auth, "audio_family_b", "Pass123456!", "音频家庭B")

	// 家庭 A 创建第二个学习档案
	res := mustDoJSON(t, familyA, "POST", server.URL+"/api/learners", map[string]string{"name": "小听众", "roleType": "child"})
	var child Learner
	_ = json.NewDecoder(res.Body).Decode(&child)
	res.Body.Close()

	// 家庭 A 在家长模式下上传私有录音
	uploadURL := server.URL + "/api/media/upload?text=" + url.QueryEscape("family secret apple") + "&speed=normal"
	req, _ := http.NewRequest("POST", uploadURL, bytes.NewReader(testWAVBytes()))
	req.Header.Set("Content-Type", "audio/wav")
	res, err := familyA.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("upload private audio failed: %d %s", res.StatusCode, string(body))
	}
	var uploaded Media
	_ = json.NewDecoder(res.Body).Decode(&uploaded)
	res.Body.Close()

	// 家庭 A 切换到 child 档案并进入 student 模式，仍可解析并播放该家庭私有录音
	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/session/learner", map[string]string{
		"learnerId": child.ID,
		"mode":      "student",
	})
	if res.StatusCode != 200 {
		t.Fatalf("switch learner failed: %d", res.StatusCode)
	}
	res.Body.Close()

	res = mustDoJSON(t, familyA, "POST", server.URL+"/api/media/resolve", map[string]any{
		"text":  "family secret apple",
		"speed": "normal",
	})
	if res.StatusCode != 200 {
		t.Fatalf("student resolve private audio failed: %d", res.StatusCode)
	}
	var resolved Media
	_ = json.NewDecoder(res.Body).Decode(&resolved)
	res.Body.Close()
	if resolved.ID != uploaded.ID || resolved.Scope != "personal" {
		t.Fatalf("expected child learner to resolve family personal audio %s, got %+v", uploaded.ID, resolved)
	}

	res, err = familyA.Get(server.URL + "/api/media/" + uploaded.ID + "/file")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("child learner downloading family private audio expected 200, got %d", res.StatusCode)
	}

	// 家庭 B 无法访问家庭 A 的私有录音
	res, err = familyB.Get(server.URL + "/api/media/" + uploaded.ID + "/file")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 && res.StatusCode != 403 {
		t.Fatalf("familyB accessing familyA private audio expected 404/403, got %d", res.StatusCode)
	}
}
