package main

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestWriterMutexSharedAcrossOwners 验证所有 owner 作用域共用 root 的同一把写锁，
// 且 scope() 不再缓存旧实例（每次新建轻量 store，但共享同一 writerMutex）。
func TestWriterMutexSharedAcrossOwners(t *testing.T) {
	s, _ := testStore(t)
	a1 := s.scope("owner-a")
	a2 := s.scope("owner-a")
	b := s.scope("owner-b")
	public := s.scope("@public")

	// scope 不缓存：同一 owner 两次调用得到不同实例，但归属与 root 一致。
	if a1 == a2 {
		t.Fatal("scope() 不应缓存并返回同一实例")
	}
	if a1.owner != "owner-a" || a2.owner != "owner-a" || b.owner != "owner-b" || public.owner != "@public" {
		t.Fatalf("scope owner 错误 a1=%q a2=%q b=%q public=%q", a1.owner, a2.owner, b.owner, public.owner)
	}
	if a1.root != s || b.root != s || public.root != s {
		t.Fatal("scoped store 的 root 应指向根 store")
	}
	// 从 scoped store 再调用 scope 应回到 root 并新建对应 owner 的实例。
	c := b.scope("owner-c")
	if c.owner != "owner-c" || c.root != s {
		t.Fatalf("scoped store 再 scope 错误 owner=%q root=%p", c.owner, c.root)
	}

	// 核心断言：root、每个 owner、@public 与嵌套 scope 的 writerMutex 是同一指针。
	want := s.writerMutex()
	for name, sc := range map[string]*store{
		"owner-a-1": a1, "owner-a-2": a2, "owner-b": b,
		"@public": public, "owner-c": c, "root": s,
	} {
		if got := sc.writerMutex(); got != want {
			t.Fatalf("%s 的 writerMutex 与 root 不共享 got=%p root=%p", name, got, want)
		}
	}
}

// TestWriterMutexFallbackForDirectStore 验证未设 root 的直接构造 store
// （如 &store{DB: db}）回退到自身锁字段，且其 scope 子实例共享这把锁。
func TestWriterMutexFallbackForDirectStore(t *testing.T) {
	s, _ := testStore(t)
	direct := &store{DB: s.DB}
	if direct.writerMutex() != &direct.writeMu {
		t.Fatalf("无 root 时 writerMutex 应回退自身字段 got=%p want=%p", direct.writerMutex(), &direct.writeMu)
	}
	child := direct.scope("child-owner")
	if child.root != direct {
		t.Fatalf("direct.scope 的 root 应为 direct 本身 got=%p want=%p", child.root, direct)
	}
	if child.writerMutex() != direct.writerMutex() {
		t.Fatal("direct 的 scoped 子实例应共享 direct 的锁")
	}
}

// TestCrossOwnerWriteBlocksOnSharedLock 确定性验证：测试持有 owner A 的共享锁时，
// owner B 的 saveAttempt 不能完成；解锁后应完成并落盘。
// 修复前（per-owner 独立锁）B 会在 A 持锁期间直接完成，本测试即失败。
func TestCrossOwnerWriteBlocksOnSharedLock(t *testing.T) {
	s, _ := testStore(t)
	a := s.scope("lock-owner-a")
	b := s.scope("lock-owner-b")
	card := seedCards[0]
	if err := b.put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}

	a.writerMutex().Lock()
	locked := true
	defer func() {
		if locked {
			a.writerMutex().Unlock()
		}
	}()

	entered := make(chan struct{})
	done := make(chan error, 1)
	attemptID := "cross-owner-blocked-attempt"
	go func() {
		close(entered)
		_, err := b.saveAttempt(Attempt{
			ID: attemptID, CardID: card.ID, Mode: "translate",
			Answer: "apple", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		})
		done <- err
	}()
	<-entered

	// 持锁期间 B 的写不得完成（此时除非锁未共享，否则不可能返回）。
	select {
	case err := <-done:
		t.Fatalf("跨 owner 写未被共享锁串行：A 持锁时 B 的 saveAttempt 已完成 err=%v", err)
	case <-time.After(150 * time.Millisecond):
	}

	a.writerMutex().Unlock()
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("解锁后 B 的 saveAttempt 失败：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("解锁后 B 的 saveAttempt 未完成，可能死锁")
	}

	var saved Attempt
	if err := b.get("attempts", attemptID, &saved); err != nil {
		t.Fatalf("B 的 attempt 未落盘：%v", err)
	}
	if saved.Result != "correct" {
		t.Fatalf("B 的 attempt 判分错误：%+v", saved)
	}
}

// TestConcurrentCrossOwnerAttempts 验证同 owner 基本写回归与跨 owner 并发写在共享锁下无丢失。
func TestConcurrentCrossOwnerAttempts(t *testing.T) {
	s, _ := testStore(t)
	owners := []string{"conc-a", "conc-b", "conc-c"}
	card := seedCards[0]
	for _, owner := range owners {
		if err := s.scope(owner).put("cards", card.ID, card); err != nil {
			t.Fatal(err)
		}
	}
	const perOwner = 12
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var wg sync.WaitGroup
	errs := make(chan error, len(owners)*perOwner)
	for _, owner := range owners {
		for i := 0; i < perOwner; i++ {
			wg.Add(1)
			go func(owner string, i int) {
				defer wg.Done()
				id := fmt.Sprintf("conc-%s-%d", owner, i)
				_, err := s.scope(owner).saveAttempt(Attempt{
					ID: id, CardID: card.ID, Mode: "translate",
					Answer: "apple", CreatedAt: now,
				})
				if err != nil {
					errs <- fmt.Errorf("%s: %w", id, err)
				}
			}(owner, i)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for _, owner := range owners {
		items, err := s.scope(owner).list("attempts")
		if err != nil {
			t.Fatalf("%s list attempts: %v", owner, err)
		}
		if len(items) != perOwner {
			t.Fatalf("%s attempts 数=%d 期望 %d", owner, len(items), perOwner)
		}
	}
}
