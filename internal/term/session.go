// Package term 管理"网关常驻"的终端会话。
//
// 第一阶段：浏览器一断开，网关就关掉 SSH；浏览器回来再重新 SSH、重新 attach tmux，
// tmux 重画整屏。手机锁屏几秒就断，所以这种"重来一遍"非常频繁，屏幕会闪，还要等 SSH 握手。
//
// 第二阶段（本包）：SSH 连接由网关持有，不跟着浏览器走。浏览器只是"订阅者"，
// 来了就订阅，走了就退订，会话照常在网关里收输出、存进环形缓冲。浏览器回来时报告
// "我收到哪了"，网关把缺的那一段补给它即可。
//
// 这也是以后做"Agent 在等你"通知的前提：浏览器全关了，网关仍然看得到输出。
package term

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	ringSize = 2 << 20 // 每个会话缓存最近 2 MiB 输出
	// replayMax：浏览器需要"从头重放"时，缓存不超过这么多就直接发；
	// 更大（或者开头已经被裁掉）就让 tmux 重新 attach，由 tmux 发一屏精确的重画，
	// 比把 2 MiB 历史输出推给手机快得多。
	replayMax  = 256 << 10
	subBuffer  = 64 // 每个订阅者最多积压 64 块输出，再多说明它太慢，断开让它按偏移重连
	readChunk  = 32 << 10
	inputQueue = 64
	inputChunk = 32 << 10
	inputWait  = 10 * time.Second
	maxViewers = 8 // 同一个会话最多同时打开的浏览器窗口
	maxCols    = 500
	maxRows    = 200
)

// 会话状态。
const (
	StateRunning = "running"
	StateExited  = "exited" // 远端 tmux 客户端正常结束（tmux 退出或被 detach）
	StateLost    = "lost"   // SSH 连接断了
	StateClosed  = "closed" // 网关主动关闭（空闲太久、删除主机、网关重启、需要刷新）
)

var (
	ErrClosed         = errors.New("会话已结束")
	ErrInputBusy      = errors.New("主机长时间没有读取输入")
	ErrTooManyViewers = errors.New("这个会话打开的窗口太多了")
	// errNeedFresh：浏览器需要整屏重画，但缓存不适合重放，需要重新 attach tmux。
	errNeedFresh = errors.New("need fresh attach")
)

// Remote 是主机上正在运行的那个 tmux 客户端（一条 SSH 通道）。
// 本包只通过这几个函数和它打交道，不直接依赖 SSH，所以测试时可以用内存管道代替。
type Remote struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	Stderr io.Reader // 可以为 nil
	Resize func(cols, rows int) error
	// Wait 阻塞到远端程序结束。exited=true 表示程序自己结束了（code 是退出码），
	// false 表示连接断了。
	Wait  func() (code int, exited bool)
	Close func()
}

// Chunk 是一段输出，以及它第一个字节的绝对偏移。
type Chunk struct {
	Offset uint64
	Data   []byte
}

// Event 是会话结束的通知。
type Event struct {
	State  string
	Code   int
	Reason string
}

// SizeNote 告诉某个窗口当前终端尺寸，以及尺寸是不是由它说了算。
type SizeNote struct {
	Cols, Rows int
	Own        bool
}

// Sub 是一个订阅者，对应浏览器的一条 WebSocket 连接。
type Sub struct {
	C      chan Chunk
	Events chan Event
	Size   chan SizeNote // 只关心最新值
	done   chan struct{}
	once   sync.Once
	viewer string // 浏览器窗口的 id；同一窗口重连时 id 不变
}

func (s *Sub) Done() <-chan struct{} { return s.done }
func (s *Sub) close()                { s.once.Do(func() { close(s.done) }) }

type Session struct {
	ID     string // 每次新建都不同；浏览器的偏移量只对同一个 ID 有效
	Key    string
	Owner  int64
	HostID int64

	remote   *Remote
	input    chan []byte
	pumps    sync.WaitGroup
	finished chan struct{}
	onEnd    func(*Session)
	sizeMu   sync.Mutex // 保证尺寸变化按顺序发给主机

	mu        sync.Mutex
	buf       *ring
	subs      map[*Sub]struct{}
	state     string
	code      int
	reason    string
	cols      int
	rows      int
	sizeBy    string    // 哪个窗口说了算尺寸；"" 表示没人
	idleSince time.Time // 最后一个窗口离开的时间；有人看着时为零值
}

func newSession(key string, owner, hostID int64, r *Remote, cols, rows int, onEnd func(*Session)) *Session {
	s := &Session{
		ID: newID(), Key: key, Owner: owner, HostID: hostID,
		remote: r, input: make(chan []byte, inputQueue), finished: make(chan struct{}), onEnd: onEnd,
		buf: newRing(ringSize), subs: map[*Sub]struct{}{}, state: StateRunning,
		cols: cols, rows: rows, idleSince: time.Now(),
	}
	s.pumps.Add(1)
	go s.pump(r.Stdout)
	if r.Stderr != nil {
		s.pumps.Add(1)
		go s.pump(r.Stderr)
	}
	go s.writer()
	go func() {
		code, exited := r.Wait()
		s.waitPumps(3 * time.Second) // 先把剩下的输出读完，再宣布结束
		if exited {
			s.end(StateExited, code, "")
		} else {
			s.end(StateLost, -1, "与主机的连接断开了")
		}
	}()
	return s
}

// pump 把主机的输出读进来：写进环形缓冲，再分发给每个订阅者。
func (s *Session) pump(rd io.Reader) {
	defer s.pumps.Done()
	buf := make([]byte, readChunk)
	for {
		n, err := rd.Read(buf)
		if n > 0 {
			s.broadcast(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) broadcast(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	off := s.buf.end()
	s.buf.write(p)
	for sub := range s.subs {
		select {
		case sub.C <- Chunk{Offset: off, Data: append([]byte(nil), p...)}:
		default:
			// 这个浏览器太慢跟不上：不等它（否则会拖慢所有人），直接断开。
			// 它会带着自己的偏移量重连，从缓冲里补上缺的部分。
			s.removeSub(sub)
		}
	}
}

func (s *Session) refreshingScreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == StateClosed && s.reason == refreshScreenReason
}

// writer 是唯一往主机写输入的 goroutine。主机不读输入时，卡住的只是它，
// 不会卡住处理网页请求的代码。
func (s *Session) writer() {
	for {
		select {
		case <-s.finished:
			return
		case p := <-s.input:
			if _, err := s.remote.Stdin.Write(p); err != nil {
				return
			}
		}
	}
}

// Write 把键盘输入排队发给主机。主机读得慢时会等（这会让浏览器那边也慢下来，即"反压"），
// 最多等 inputWait，然后明确报错。绝不悄悄丢掉按键：少一个字符可能把一条命令变成另一条。
func (s *Session) Write(ctx context.Context, p []byte) error {
	for len(p) > 0 {
		select {
		case <-s.finished: // 已经结束就别再排队了（否则可能"写成功"但永远发不出去）
			return ErrClosed
		default:
		}
		n := min(len(p), inputChunk)
		chunk := append([]byte(nil), p[:n]...)
		t := time.NewTimer(inputWait)
		select {
		case s.input <- chunk:
			t.Stop()
		case <-s.finished:
			t.Stop()
			return ErrClosed
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
			return ErrInputBusy
		}
		p = p[n:]
	}
	return nil
}

// attach 注册一个订阅者，并算出它缺了哪些输出。
//
// sid/offset 是浏览器上次收到的位置。三种情况：
//  1. 同一个会话、偏移还在缓冲里：只补缺的那段（最常见，手机锁屏回来就是这种）。
//  2. 对不上（新打开的页面、会话换过了），但缓冲小且完整：清屏后从头重放。
//  3. 对不上，且缓冲大或开头已被裁掉：返回 errNeedFresh，由 Manager 重新 attach tmux。
func (s *Session) attach(viewer, sid string, offset uint64, hasOffset bool) (sub *Sub, backlog []byte, start uint64, reset bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != StateRunning {
		return nil, nil, 0, false, ErrClosed
	}
	if len(s.subs) >= maxViewers {
		return nil, nil, 0, false, ErrTooManyViewers
	}
	if hasOffset && sid == s.ID {
		if b, ok := s.buf.since(offset); ok {
			backlog, start = b, offset
		} else {
			reset = true
		}
	} else {
		reset = true
	}
	if reset {
		if s.buf.start > 0 || len(s.buf.data) > replayMax {
			return nil, nil, 0, false, errNeedFresh
		}
		backlog, start = s.buf.all(), s.buf.start
	}
	sub = &Sub{
		C:      make(chan Chunk, subBuffer),
		Events: make(chan Event, 1),
		Size:   make(chan SizeNote, 1),
		done:   make(chan struct{}),
		viewer: viewer,
	}
	sub.Size <- SizeNote{Cols: s.cols, Rows: s.rows, Own: s.sizeBy == viewer}
	s.subs[sub] = struct{}{}
	s.idleSince = time.Time{}
	return sub, backlog, start, reset, nil
}

// Detach 移除一个订阅者（浏览器断开时调用）。
func (s *Session) Detach(sub *Sub) {
	if sub == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subs[sub]; ok {
		s.removeSub(sub)
	}
}

// removeSub 必须在持有 mu 时调用。
func (s *Session) removeSub(sub *Sub) {
	delete(s.subs, sub)
	sub.close()
	if len(s.subs) == 0 && s.state == StateRunning {
		s.idleSince = time.Now()
	}
	// 说了算尺寸的窗口彻底走了，就没人说了算；下一个报尺寸的窗口接手。
	if s.sizeBy == sub.viewer {
		for other := range s.subs {
			if other.viewer == sub.viewer {
				return
			}
		}
		s.sizeBy = ""
	}
}

// Resize 处理某个窗口报来的尺寸。
//
// 手机和电脑同时开着同一个会话时，终端只能有一个尺寸。规则是：谁最近"动手"了
// （take=true：刚打开、或者按了键），谁说了算；其他窗口只是窗口大小变了（take=false），
// 只有在它本来就说了算、或者没人说了算时才生效。否则口袋里的手机一重连，
// 就会把桌上电脑的终端缩成手机那么窄。
func (s *Session) Resize(sub *Sub, cols, rows int, take bool) {
	if cols < 2 || rows < 1 || cols > maxCols || rows > maxRows {
		return
	}
	s.sizeMu.Lock()
	defer s.sizeMu.Unlock()
	s.mu.Lock()
	if _, ok := s.subs[sub]; !ok {
		s.mu.Unlock()
		return
	}
	if !take && s.sizeBy != "" && s.sizeBy != sub.viewer {
		// 不生效，但告诉它当前尺寸，让它跟着显示
		sendSize(sub, SizeNote{Cols: s.cols, Rows: s.rows, Own: false})
		s.mu.Unlock()
		return
	}
	changed := s.cols != cols || s.rows != rows || s.sizeBy != sub.viewer
	s.cols, s.rows, s.sizeBy = cols, rows, sub.viewer
	for x := range s.subs {
		if changed || x == sub {
			sendSize(x, SizeNote{Cols: cols, Rows: rows, Own: x.viewer == sub.viewer})
		}
	}
	running := s.state == StateRunning
	s.mu.Unlock()
	if running && changed {
		_ = s.remote.Resize(cols, rows)
	}
}

// sendSize 只保留最新的尺寸通知：旧的还没被取走就替换掉。
func sendSize(sub *Sub, n SizeNote) {
	select {
	case <-sub.Size:
	default:
	}
	select {
	case sub.Size <- n:
	default:
	}
}

func (s *Session) State() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Idle 报告会话是否没人看，以及从什么时候开始没人看。
func (s *Session) Idle() (bool, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.idleSince.IsZero(), s.idleSince
}

// Viewers 返回当前打开的窗口数。
func (s *Session) Viewers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

// Close 由网关主动结束会话。tmux 在主机上继续运行，只是网关这条连接断开。
func (s *Session) Close(reason string) { s.end(StateClosed, 0, reason) }

// end 只会生效一次：设置最终状态、通知所有订阅者、断开 SSH。
func (s *Session) end(state string, code int, reason string) {
	s.mu.Lock()
	if s.state != StateRunning {
		s.mu.Unlock()
		return
	}
	s.state, s.code, s.reason = state, code, reason
	ev := Event{State: state, Code: code, Reason: reason}
	for sub := range s.subs {
		select {
		case sub.Events <- ev:
		default:
		}
		sub.close()
	}
	s.subs = map[*Sub]struct{}{}
	close(s.finished)
	s.mu.Unlock()

	s.remote.Close()
	if s.onEnd != nil {
		s.onEnd(s)
	}
}

func (s *Session) waitPumps(limit time.Duration) {
	done := make(chan struct{})
	go func() {
		s.pumps.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
