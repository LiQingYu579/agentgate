package auth

import (
	"sync"
	"time"
)

// Limiter 记录每个来源（这里是 IP）的登录失败次数：在 window 时间内失败
// 达到 max 次，就暂时拒绝该来源继续尝试，防止暴力猜密码。
// 数据只在内存里，网关重启会清零，对自用场景足够。
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	now    func() time.Time
	m      map[string]*entry
}

type entry struct {
	fails int
	reset time.Time
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, now: time.Now, m: map[string]*entry{}}
}

// Allow 报告该来源现在是否还能尝试登录。
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[key]
	if e == nil {
		return true
	}
	if l.now().After(e.reset) {
		delete(l.m, key)
		return true
	}
	return e.fails < l.max
}

// Fail 记一次失败。
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e := l.m[key]
	if e == nil || now.After(e.reset) {
		e = &entry{reset: now.Add(l.window)}
		l.m[key] = e
	}
	e.fails++
	// 顺手清理过期记录，防止 map 无限增长。
	if len(l.m) > 10000 {
		for k, v := range l.m {
			if now.After(v.reset) {
				delete(l.m, k)
			}
		}
	}
}

// Reset 在登录成功后清除该来源的失败记录。
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.m, key)
	l.mu.Unlock()
}
