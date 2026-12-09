package term

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrTooMany      = errors.New("打开的会话太多了，先关掉一些")
	ErrShuttingDown = errors.New("网关正在重启")
)

const maxPerUser = 16
const refreshScreenReason = "刷新整屏"

// StartFunc 在主机上启动（attach）tmux，返回连接好的 Remote。由 server 包提供。
type StartFunc func(ctx context.Context, cols, rows int) (*Remote, error)

// OpenRequest 描述浏览器想打开哪个会话、上次收到哪了。
type OpenRequest struct {
	Owner         int64
	HostID        int64
	Name          string // tmux 会话名
	Identity      string // 任务终端只复用绑定到同一远端会话的连接
	TaskID        int64
	Role          string
	Cols, Rows    int    // 需要新建时的初始尺寸
	Viewer        string // 浏览器窗口 id
	SID           string // 上次连接的会话 ID
	Offset        uint64 // 上次收到的位置
	HasOffset     bool
	Start         StartFunc
	Observe       ObserveFunc
	NotifyWaiting func(WaitingItem)
}

// Opened 是 Open 的结果。Backlog 是需要先补发的输出（从 Start 偏移开始），
// Reset 为 true 时浏览器要先清屏。
type Opened struct {
	Session *Session
	Sub     *Sub
	Backlog []byte
	Start   uint64
	Reset   bool
}

// Manager 管理网关上所有常驻会话。同一个用户、同一台主机、同一个 tmux 会话名，
// 只对应一个 Session，多个浏览器窗口共享它。
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	starting map[string]chan struct{} // 正在建立 SSH 的会话，防止两个窗口同时连两次
	watches  map[string]*attentionWatch
	closing  bool
	idle     time.Duration
	stop     chan struct{}
}

// NewManager 创建管理器。没有任何窗口查看超过 idle 的会话会被关闭（tmux 不受影响）。
func NewManager(idle time.Duration) *Manager {
	m := &Manager{
		sessions: map[string]*Session{},
		starting: map[string]chan struct{}{},
		watches:  map[string]*attentionWatch{},
		idle:     idle,
		stop:     make(chan struct{}),
	}
	go m.reap()
	return m
}

func sessionKey(owner, hostID int64, name string) string {
	return fmt.Sprintf("%d/%d/%s", owner, hostID, name)
}

// Open 找到（或新建）会话并订阅它。
func (m *Manager) Open(ctx context.Context, req OpenRequest) (*Opened, error) {
	key := sessionKey(req.Owner, req.HostID, req.Name)
	if req.Identity != "" {
		key += "/" + req.Identity
	}
	// 最多试三次：遇到"会话刚好结束"或"需要重新 attach"时换一个新的再试。
	for attempt := 0; attempt < 3; attempt++ {
		s, err := m.get(ctx, key, req)
		if err != nil {
			return nil, err
		}
		sub, backlog, start, reset, err := s.attach(req.Viewer, req.SID, req.Offset, req.HasOffset)
		switch {
		case err == nil:
			return &Opened{Session: s, Sub: sub, Backlog: backlog, Start: start, Reset: reset}, nil
		case errors.Is(err, errNeedFresh):
			// 其他正在看这个会话的窗口会收到 closed 事件，然后自动重连到新会话。
			s.Close(refreshScreenReason)
		case errors.Is(err, ErrClosed):
			m.forget(s)
		default:
			return nil, err
		}
	}
	return nil, errors.New("无法打开会话，请稍后再试")
}

// get 返回正在运行的会话；没有就新建。
func (m *Manager) get(ctx context.Context, key string, req OpenRequest) (*Session, error) {
	for {
		m.mu.Lock()
		if m.closing {
			m.mu.Unlock()
			return nil, ErrShuttingDown
		}
		if s := m.sessions[key]; s != nil && s.State() == StateRunning {
			m.ensureWatch(key, req)
			m.mu.Unlock()
			return s, nil
		}
		if ch, ok := m.starting[key]; ok {
			// 另一个窗口正在连这个会话：等它连好，然后直接复用。
			m.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if m.countOwner(req.Owner) >= maxPerUser {
			m.mu.Unlock()
			return nil, ErrTooMany
		}
		ch := make(chan struct{})
		m.starting[key] = ch
		m.mu.Unlock()

		// 建 SSH 可能要几秒，这期间不持有锁，其他会话不受影响。
		r, err := req.Start(ctx, req.Cols, req.Rows)

		m.mu.Lock()
		delete(m.starting, key)
		close(ch)
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		if m.closing {
			m.mu.Unlock()
			r.Close()
			return nil, ErrShuttingDown
		}
		s := newSession(key, req.Owner, req.HostID, r, req.Cols, req.Rows, m.forget)
		m.sessions[key] = s
		m.ensureWatch(key, req)
		m.mu.Unlock()
		return s, nil
	}
}

// countOwner 必须在持有 mu 时调用。
func (m *Manager) countOwner(owner int64) int {
	n := 0
	for _, s := range m.sessions {
		if s.Owner == owner {
			n++
		}
	}
	return n
}

// forget 把结束了的会话从表里拿掉（会话结束时自动调用）。
func (m *Manager) forget(s *Session) {
	m.mu.Lock()
	if m.sessions[s.Key] == s {
		delete(m.sessions, s.Key)
		if watch := m.watches[s.Key]; watch != nil && s.refreshingScreen() {
			watch.awaitingReattach = time.Now()
		} else {
			m.stopWatch(s.Key)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) snapshot(match func(*Session) bool) []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Session
	for _, s := range m.sessions {
		if match(s) {
			out = append(out, s)
		}
	}
	return out
}

// CloseHost 关闭某用户连到某主机的所有会话（删除主机时调用）。
func (m *Manager) CloseHost(owner, hostID int64, reason string) {
	m.mu.Lock()
	for key, watch := range m.watches {
		if watch.owner == owner && watch.hostID == hostID {
			m.stopWatch(key)
		}
	}
	m.mu.Unlock()
	for _, s := range m.snapshot(func(s *Session) bool { return s.Owner == owner && s.HostID == hostID }) {
		s.Close(reason)
	}
}

// Count 返回当前常驻的会话数（给日志和测试用）。
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Shutdown 在网关停止时调用：拒绝新会话，关闭所有会话。
// 浏览器会收到 closed 事件并自动重连，网关重启后会重新 attach tmux。
func (m *Manager) Shutdown() {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	m.closing = true
	close(m.stop)
	for key := range m.watches {
		m.stopWatch(key)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range m.snapshot(func(*Session) bool { return true }) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Close("网关正在重启")
		}()
	}
	wg.Wait()
}

// reap 定期关闭长时间没人看的会话，释放 SSH 连接。
func (m *Manager) reap() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
		}
		m.reapOnce(time.Now())
	}
}

func (m *Manager) reapOnce(now time.Time) {
	m.mu.Lock()
	for key, watch := range m.watches {
		if !watch.awaitingReattach.IsZero() && now.Sub(watch.awaitingReattach) > 20*time.Second {
			m.stopWatch(key)
		}
	}
	m.mu.Unlock()
	for _, s := range m.snapshot(func(*Session) bool { return true }) {
		if idle, since := s.Idle(); idle && now.Sub(since) > m.idle {
			s.Close("太久没人查看")
		}
	}
}
