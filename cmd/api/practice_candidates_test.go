package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func practiceCandidateStore(t testing.TB) *store {
	t.Helper()
	s, err := openStore(filepath.Join(t.TempDir(), "practice.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func putPracticeCandidateFixture(t *testing.T, s *store, owner, kind, id string, body any) {
	t.Helper()
	if err := s.scope(owner).put(kind, id, body); err != nil {
		t.Fatal(err)
	}
}

func TestManualPracticeCandidateCards(t *testing.T) {
	s := practiceCandidateStore(t)
	const owner = "author"
	for _, group := range []Collection{
		{ID: "active", Name: "Active"},
		{ID: "archived", Name: "Archived", Archived: true},
		{ID: "deleted", Name: "Deleted", Deleted: true},
	} {
		putPracticeCandidateFixture(t, s, owner, "collections", group.ID, group)
	}
	const quotedID = "card'?-中"
	for _, card := range []Card{
		{ID: quotedID, CollectionID: "active", Word: "apple", Type: "word"},
		{ID: "sentence", CollectionID: "active", Word: "I like apples.", Type: "sentence"},
		{ID: "loose", Word: "sunny", Type: "word"},
		{ID: "archived-card", CollectionID: "archived", Word: "little", Type: "word"},
		{ID: "old-group-card", CollectionID: "deleted", Word: "happy", Type: "word"},
		{ID: "deleted-card", CollectionID: "active", Word: "butterfly", Type: "word", Deleted: true},
	} {
		putPracticeCandidateFixture(t, s, owner, "cards", card.ID, card)
	}
	putPracticeCandidateFixture(t, s, "other", "cards", "foreign-card", Card{ID: "foreign-card", Word: "other", Type: "word"})
	putPracticeCandidateFixture(t, s, owner, "attempts", "foreign-card", Attempt{ID: "foreign-card"})
	// Decoding this row as a Card would fail if it reached the Go loader.
	putPracticeCandidateFixture(t, s, owner, "cards", "unselected", json.RawMessage(`{"id":"unselected","word":[]}`))
	putPracticeCandidateFixture(t, s, "other", "cards", quotedID, json.RawMessage(`{"word":[]}`))

	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const unavailableGroup = "请选择可用的卡片库"
	const unavailableCard = "部分卡片已删除或移出当前卡片库，请重新选择"
	for _, tc := range []struct {
		name, collection, groupName string
		ids                         []string
		issue                       string
	}{
		{"active", "active", "Active", []string{quotedID, "sentence"}, ""},
		{"all", "all", "全部卡片库", []string{quotedID, "archived-card"}, ""},
		{"unassigned", "unassigned", "未分组", []string{"loose", "archived-card", "old-group-card"}, ""},
		{"archived collection", "archived", "", []string{"archived-card"}, unavailableGroup},
		{"deleted collection", "deleted", "", []string{"old-group-card"}, unavailableGroup},
		{"moved", "active", "", []string{quotedID, "loose"}, unavailableCard},
		{"deleted card", "all", "", []string{"deleted-card"}, unavailableCard},
		{"foreign card", "all", "", []string{"foreign-card"}, unavailableCard},
		{"missing card", "all", "", []string{"missing"}, unavailableCard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := practiceConfig{CollectionID: tc.collection, Scope: "all", Selection: "manual", CardIDs: tc.ids,
				Counts: map[string]int{"translate": 1}}
			name, cards, candidates, err := practiceCandidates(tx, owner, config)
			if tc.issue != "" {
				var issue practiceIssue
				if !errors.As(err, &issue) || issue != (practiceIssue{400, tc.issue}) {
					t.Fatalf("got %v, want 400 %q", err, tc.issue)
				}
				return
			}
			want := slices.Clone(tc.ids)
			slices.Sort(want)
			slices.Sort(candidates["translate"])
			if err != nil || name != tc.groupName || len(cards) != len(want) || !slices.Equal(candidates["translate"], want) {
				t.Fatalf("got group %q, cards %v, candidates %v, error %v", name, cards, candidates, err)
			}
		})
	}

	config := practiceConfig{Title: "Ordered practice", CollectionID: "active", Scope: "all", Selection: "manual",
		CardIDs: []string{"sentence", quotedID}, Counts: map[string]int{"word-order": 1, "order": 1}}
	picks := []practicePick{{quotedID, "word-order"}, {"sentence", "order"}}
	paper, _, err := composePractice(tx, owner, config, picks)
	if err != nil || len(paper.Questions) != 2 || paper.Questions[0].Card.ID != quotedID || paper.Questions[1].Card.ID != "sentence" {
		t.Fatalf("expected eligible picks in preview order, got %+v, %v", paper, err)
	}
	config.CardIDs = []string{"unselected"}
	_, _, _, err = practiceCandidates(tx, owner, config)
	var decodeError *json.UnmarshalTypeError
	if !errors.As(err, &decodeError) {
		t.Fatalf("expected selected card decode error, got %v", err)
	}
}

func TestManualPracticeCandidateProgress(t *testing.T) {
	s := practiceCandidateStore(t)
	const owner = "author"
	const recentID = "recent'?-中"
	ids := []string{recentID, "older", "untouched"}
	for _, id := range ids {
		putPracticeCandidateFixture(t, s, owner, "cards", id, Card{ID: id, Word: "apple", Type: "word"})
	}
	now := time.Now().UTC()
	recent := now.Add(-time.Hour).Format(time.RFC3339Nano)
	older := now.Add(-48 * time.Hour).Format(time.RFC3339Nano)
	for _, attempt := range []Attempt{
		{ID: "older-result", CardID: recentID, Mode: "translate", Result: "incorrect", CreatedAt: older},
		{ID: "b", CardID: recentID, Mode: "translate", Result: "correct", CreatedAt: recent},
		{ID: "a", CardID: recentID, Mode: "translate", Result: "incorrect", CreatedAt: recent},
		{ID: "old-mistake", CardID: "older", Mode: "translate", Result: "incorrect", CreatedAt: older},
		{ID: "other-mode", CardID: "untouched", Mode: "dictation", Result: "correct", CreatedAt: recent},
	} {
		putPracticeCandidateFixture(t, s, owner, "attempts", attempt.ID, attempt)
	}
	putPracticeCandidateFixture(t, s, "other", "attempts", "other-owner", Attempt{
		ID: "other-owner", CardID: "untouched", Mode: "translate", Result: "correct", CreatedAt: recent,
	})
	// The body is valid JSON but cannot be decoded into an Attempt.
	putPracticeCandidateFixture(t, s, owner, "attempts", "unrelated", json.RawMessage(`{"cardId":"other-card","answer":[]}`))
	putPracticeCandidateFixture(t, s, "other", "attempts", "bad-foreign", json.RawMessage(`{"cardId":"untouched","answer":[]}`))

	check := func(selection, scope string) ([]string, error) {
		t.Helper()
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		config := practiceConfig{CollectionID: "all", Scope: scope, Selection: selection, Counts: map[string]int{"translate": 1}}
		if selection == "manual" {
			config.CardIDs = ids
		}
		_, _, candidates, err := practiceCandidates(tx, owner, config)
		slices.Sort(candidates["translate"])
		return candidates["translate"], err
	}
	for _, tc := range []struct {
		scope string
		want  []string
	}{
		{"all", []string{"older", recentID, "untouched"}},
		{"due", []string{"older", "untouched"}},
		{"mistakes", []string{"older"}},
	} {
		got, err := check("manual", tc.scope)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s got %v, %v, want %v", tc.scope, got, err, tc.want)
		}
	}
	var decodeError *json.UnmarshalTypeError
	if _, err := check("random", "due"); !errors.As(err, &decodeError) {
		t.Fatalf("expected random selection to read all attempts, got %v", err)
	}
	putPracticeCandidateFixture(t, s, owner, "attempts", "related", json.RawMessage(`{"cardId":"untouched","answer":[]}`))
	if _, err := check("manual", "due"); !errors.As(err, &decodeError) {
		t.Fatalf("expected selected attempt decode error, got %v", err)
	}
	if got, err := check("manual", "all"); err != nil || len(got) != len(ids) {
		t.Fatalf("scope all should skip attempt history, got %v, %v", got, err)
	}
}

func BenchmarkManualPracticeComposition(b *testing.B) {
	for _, size := range []int{100, 10000} {
		b.Run(fmt.Sprintf("cards=%d", size), func(b *testing.B) {
			s := practiceCandidateStore(b)
			const owner = "benchmark"
			tx, err := s.Begin()
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			insert, err := tx.Prepare("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)")
			if err != nil {
				b.Fatal(err)
			}
			defer insert.Close()
			put := func(kind, id string, value any) {
				body, err := json.Marshal(value)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := insert.Exec(owner, kind, id, string(body)); err != nil {
					b.Fatal(err)
				}
			}
			config := practiceConfig{Title: "Benchmark", CollectionID: "all", Selection: "manual", Counts: map[string]int{"translate": 10}}
			for i := range size {
				card := seedCards[i%len(seedCards)]
				card.ID = fmt.Sprintf("card-%05d", i)
				put("cards", card.ID, card)
				if i%(size/10) == 0 {
					config.CardIDs = append(config.CardIDs, card.ID)
				}
				for day := 1; day <= 3; day++ {
					id := fmt.Sprintf("%s-attempt-%d", card.ID, day)
					created := time.Date(2020, time.January, day, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
					put("attempts", id, Attempt{ID: id, CardID: card.ID, Mode: "translate", Answer: card.Word,
						Result: "correct", RuleVersion: 1, CreatedAt: created})
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			for _, scope := range []string{"all", "due"} {
				config.Scope = scope
				b.Run(scope, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						tx, err := s.Begin()
						if err != nil {
							b.Fatal(err)
						}
						paper, _, err := composePractice(tx, owner, config, nil)
						rollbackErr := tx.Rollback()
						if err != nil || rollbackErr != nil || len(paper.Questions) != 10 {
							b.Fatalf("got %d questions, compose error %v, rollback error %v", len(paper.Questions), err, rollbackErr)
						}
					}
				})
			}
		})
	}
}
