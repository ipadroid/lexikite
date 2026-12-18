package main

import (
	"sync"
	"time"
)

// authWindow 是单个键在一个窗口内的计数与到期时间。
type authWindow struct {
	count int
	until time.Time
}

// boundedWindow 是固定容量、固定类别的限流桶：容量满后拒绝新键，
// 不驱逐已有（未过期）键的计数——避免 LRU 驱逐让暴力破解计数失效。
// 过期键由定时清扫（每次调用时检查，至多每 15 秒全表扫一次）回收。
type boundedWindow struct {
	mu        sync.Mutex
	items     map[string]authWindow
	capacity  int
	nextSweep time.Time
}

func newBoundedWindow(capacity int) *boundedWindow {
	return &boundedWindow{items: make(map[string]authWindow), capacity: capacity}
}

func (b *boundedWindow) limited(key string, limit int, duration time.Duration) bool {
	return b.limitedAt(key, limit, duration, time.Now())
}

// limitedAt 返回 true 表示应拒绝（已达上限或桶满且为新键）。
func (b *boundedWindow) limitedAt(key string, limit int, duration time.Duration, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !now.Before(b.nextSweep) {
		for k, v := range b.items {
			if !now.Before(v.until) {
				delete(b.items, k)
			}
		}
		b.nextSweep = now.Add(15 * time.Second)
	}
	v, ok := b.items[key]
	if !ok && len(b.items) >= b.capacity {
		return true
	}
	if !ok || !now.Before(v.until) {
		v = authWindow{until: now.Add(duration)}
	}
	if v.count >= limit {
		return true
	}
	v.count++
	b.items[key] = v
	return false
}

func (b *boundedWindow) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items)
}
