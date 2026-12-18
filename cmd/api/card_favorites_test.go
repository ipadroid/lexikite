package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 卡片收藏（按学习档案）：toggle 双向、列表、档案隔离、跨家庭拒绝、学生仅自己档案、
// 不存在卡拒绝、已删卡列表跳过。与每日设置共用归属校验口径，但学生可切换自己档案的收藏。
type cardFavoritesFixture struct {
	t    *testing.T
	s    *store
	mux  *http.ServeMux
	user User
}

func newCardFavoritesFixture(t *testing.T) *cardFavoritesFixture {
	f := &cardFavoritesFixture{t: t, s: practiceCandidateStore(t), mux: http.NewServeMux(),
		user: User{ID: "family", ActiveLearnerID: "child"}}
	if err := f.s.initCardFavorites(); err != nil {
		t.Fatal(err)
	}
	f.s.cardFavoriteRoutes(f.mux)
	f.exec("INSERT INTO learners(id,user_id,name,created_at,updated_at) VALUES ('child','family','甲','1','1'),('sibling','family','乙','2','2'),('foreign-child','other','丙','1','1')")
	f.card("card-1", "family")
	f.card("card-2", "family")
	f.card("foreign-card", "other")
	return f
}

func (f *cardFavoritesFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.s.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *cardFavoritesFixture) request(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, &f.user))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *cardFavoritesFixture) card(id, owner string) {
	f.t.Helper()
	card := Card{ID: id, Word: "apple", Meaning: "苹果", Type: "word"}
	putPracticeCandidateFixture(f.t, f.s, owner, "cards", id, card)
}

type favoriteToggleResult struct {
	CardID    string `json:"cardId"`
	Favorited bool   `json:"favorited"`
}

func (f *cardFavoritesFixture) toggle(t *testing.T, learnerID, cardID string, want int) favoriteToggleResult {
	t.Helper()
	w := f.request("POST", "/api/learners/"+learnerID+"/favorites/toggle", `{"cardId":"`+cardID+`"}`)
	if w.Code != want {
		t.Fatalf("toggle %s/%s: got %d want %d, body %s", learnerID, cardID, w.Code, want, w.Body.String())
	}
	var got favoriteToggleResult
	if want == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.CardID != cardID {
			t.Fatalf("toggle 返回 cardId=%q want %q", got.CardID, cardID)
		}
	}
	return got
}

func (f *cardFavoritesFixture) list(t *testing.T, learnerID string, want int) []cardFavoriteItem {
	t.Helper()
	w := f.request("GET", "/api/learners/"+learnerID+"/favorites", "")
	if w.Code != want {
		t.Fatalf("list %s: got %d want %d, body %s", learnerID, w.Code, want, w.Body.String())
	}
	if want != 200 {
		return nil
	}
	var got struct {
		Items []cardFavoriteItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.Items
}

func TestCardFavoritesToggleAndList(t *testing.T) {
	f := newCardFavoritesFixture(t)
	if items := f.list(t, "child", 200); len(items) != 0 {
		t.Fatalf("初始收藏应为空，got %+v", items)
	}
	// 收藏：返回权威已收藏态，列表含 cardId 与收藏时间。
	if got := f.toggle(t, "child", "card-1", 200); !got.Favorited {
		t.Fatalf("首次 toggle 应为已收藏，got %+v", got)
	}
	items := f.list(t, "child", 200)
	if len(items) != 1 || items[0].CardID != "card-1" || items[0].CreatedAt == "" {
		t.Fatalf("收藏后列表错误：%+v", items)
	}
	// 再切：返回未收藏态，列表移除；不产生重复行。
	if got := f.toggle(t, "child", "card-1", 200); got.Favorited {
		t.Fatalf("二次 toggle 应为取消收藏，got %+v", got)
	}
	if items := f.list(t, "child", 200); len(items) != 0 {
		t.Fatalf("取消收藏后列表应为空，got %+v", items)
	}
	// 连续收藏两次只剩一次切换效果的反面：toggle 语义为翻转，不是 set true。
	f.toggle(t, "child", "card-1", 200)
	f.toggle(t, "child", "card-2", 200)
	if items := f.list(t, "child", 200); len(items) != 2 {
		t.Fatalf("两卡收藏列表应有 2 项，got %+v", items)
	}
}

func TestCardFavoritesLearnerIsolation(t *testing.T) {
	f := newCardFavoritesFixture(t)
	f.toggle(t, "child", "card-1", 200)
	// 同家庭另一档案互不影响（家长会话可按任意家庭内档案读写）。
	if items := f.list(t, "sibling", 200); len(items) != 0 {
		t.Fatalf("sibling 档案被串值：%+v", items)
	}
	f.toggle(t, "sibling", "card-2", 200)
	if items := f.list(t, "child", 200); len(items) != 1 || items[0].CardID != "card-1" {
		t.Fatalf("child 档案受 sibling 操作影响：%+v", items)
	}
	// 学生会话仅当前激活档案（child）可切换与读取。
	f.user.SessionMode = sessionModeStudent
	if got := f.toggle(t, "child", "card-2", 200); !got.Favorited {
		t.Fatalf("学生收藏自己档案应成功，got %+v", got)
	}
	f.toggle(t, "sibling", "card-1", 403)
	f.list(t, "sibling", 403)
	if items := f.list(t, "child", 200); len(items) != 2 {
		t.Fatalf("学生被拒操作不应污染自己档案列表：%+v", items)
	}
}

func TestCardFavoritesCrossFamilyAndMissingCardRejected(t *testing.T) {
	f := newCardFavoritesFixture(t)
	// 跨家庭档案一律拒绝。
	f.list(t, "foreign-child", 403)
	f.toggle(t, "foreign-child", "card-1", 403)
	f.list(t, "nonexistent", 403)
	// 卡片不存在或不属本家庭拒绝收藏。
	f.toggle(t, "child", "card-missing", 404)
	f.toggle(t, "child", "foreign-card", 404)
	if items := f.list(t, "child", 200); len(items) != 0 {
		t.Fatalf("被拒收藏不应落盘：%+v", items)
	}
	// 已删除卡片同样不可收藏，且既有收藏在卡片删除后列表跳过、不报错。
	f.toggle(t, "child", "card-1", 200)
	putPracticeCandidateFixture(f.t, f.s, "family", "cards", "card-1", Card{ID: "card-1", Word: "apple", Meaning: "苹果", Type: "word", Deleted: true})
	f.toggle(t, "child", "card-1", 404)
	if items := f.list(t, "child", 200); len(items) != 0 {
		t.Fatalf("已删卡收藏应被跳过，got %+v", items)
	}
}

func TestCardFavoritesStudentModeAllowed(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/learners/child/favorites", true},
		{"POST", "/api/learners/child/favorites/toggle", true},
		{"GET", "/api/learners/child/daily-settings", true},
		{"PUT", "/api/learners/child/daily-settings", false},
		{"POST", "/api/learners/child", false},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := studentModeAllowed(r); got != tc.want {
			t.Fatalf("studentModeAllowed(%s %s)=%v want %v", tc.method, tc.path, got, tc.want)
		}
	}
}
