package term

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitEnd 等到会话一共收到 want 字节输出。
func waitEnd(t *testing.T, s *Session, want uint64) {
	t.Helper()
	for i := 0; i < 400; i++ {
		s.mu.Lock()
		e := s.buf.end()
		s.mu.Unlock()
		if e >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等不到第 %d 字节的输出", want)
}

// fakeHost 用内存管道模拟"主机上的 tmux"：测试往 out 写，就像 tmux 输出了内容；
// 从 in 读，就能看到浏览器发来的按键。
type fakeHost struct {
	out    *io.PipeWriter
	in     *io.PipeReader
	exit   chan int
	closed chan struct{}
	once   sync.Once
	sizes  chan [2]int
	remote *Remote
}

func newFakeHost() *fakeHost {
	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	h := &fakeHost{out: outW, in: inR, exit: make(chan int, 1), closed: make(chan struct{}), sizes: make(chan [2]int, 16)}
	h.remote = &Remote{
		Stdin:  inW,
		Stdout: outR,
		Resize: func(c, r int) error { h.sizes <- [2]int{c, r}; return nil },
		Wait: func() (int, bool) {
			select {
			case code := <-h.exit:
				outW.Close()
				return code, true
			case <-h.closed:
				return -1, false
			}
		},
		Close: func() {
			h.once.Do(func() {
				close(h.closed)
				outW.CloseWithError(io.EOF)
				inR.Close()
			})
		},
	}
	return h
}

func (h *fakeHost) print(t *testing.T, s string) {
	t.Helper()
	if _, err := h.out.Write([]byte(s)); err != nil {
		t.Fatalf("写入假主机输出失败: %v", err)
	}
}

func recvChunk(t *testing.T, sub *Sub) Chunk {
	t.Helper()
	select {
	case c := <-sub.C:
		return c
	case <-time.After(2 * time.Second):
		t.Fatal("等不到输出")
	}
	return Chunk{}
}

func recvEvent(t *testing.T, sub *Sub) Event {
	t.Helper()
	select {
	case e := <-sub.Events:
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("等不到结束事件")
	}
	return Event{}
}

func open(t *testing.T, m *Manager, start StartFunc, viewer, sid string, offset uint64, has bool) *Opened {
	t.Helper()
	o, err := m.Open(context.Background(), OpenRequest{Owner: 1, HostID: 1, Name: "main", Cols: 80, Rows: 24,
		Viewer: viewer, SID: sid, Offset: offset, HasOffset: has, Start: start})
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	return o
}

// starter 每次被调用就新建一个假主机，并记录调用次数。
type starter struct {
	calls atomic.Int32
	mu    sync.Mutex
	hosts []*fakeHost
}

func (s *starter) start(ctx context.Context, cols, rows int) (*Remote, error) {
	s.calls.Add(1)
	h := newFakeHost()
	s.mu.Lock()
	s.hosts = append(s.hosts, h)
	s.mu.Unlock()
	return h.remote, nil
}

func (s *starter) last() *fakeHost {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hosts[len(s.hosts)-1]
}

func TestResumeFromOffset(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}

	o := open(t, m, st.start, "win1", "", 0, false)
	if !o.Reset || o.Start != 0 || len(o.Backlog) != 0 {
		t.Fatalf("第一次打开应该是空的整屏重放: %+v", o)
	}
	h := st.last()
	h.print(t, "hello ")
	c := recvChunk(t, o.Sub)
	if c.Offset != 0 || string(c.Data) != "hello " {
		t.Fatalf("第一段输出不对: %+v", c)
	}
	received := c.Offset + uint64(len(c.Data))

	// 浏览器断开（比如手机锁屏），期间主机继续输出
	o.Session.Detach(o.Sub)
	h.print(t, "world")
	waitEnd(t, o.Session, received+5) // 等 pump 把输出写进缓冲

	// 带着偏移量回来：只补缺的部分，不清屏
	o2 := open(t, m, st.start, "win1", o.Session.ID, received, true)
	if o2.Session != o.Session {
		t.Fatal("应该复用同一个会话，而不是重新 SSH")
	}
	if o2.Reset || o2.Start != received || string(o2.Backlog) != "world" {
		t.Fatalf("续传不对: reset=%v start=%d backlog=%q", o2.Reset, o2.Start, o2.Backlog)
	}
	if st.calls.Load() != 1 {
		t.Fatalf("只应该连接主机一次，实际 %d 次", st.calls.Load())
	}

	// 偏移来自另一个会话（比如网关重启前）：清屏，整屏重放
	o3 := open(t, m, st.start, "win2", "some-old-id", 3, true)
	if !o3.Reset || o3.Start != 0 || string(o3.Backlog) != "hello world" {
		t.Fatalf("会话 ID 对不上时应该整屏重放: %+v", o3)
	}
}

func TestInputReachesHost(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	h := st.last()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 16)
		n, _ := h.in.Read(buf)
		got <- string(buf[:n])
	}()
	if err := o.Session.Write(context.Background(), []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		if s != "ls\r" {
			t.Fatalf("主机收到的是 %q", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("主机没收到输入")
	}
}

func TestTrimmedBufferNeedsFreshAttach(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	o.Session.Detach(o.Sub)
	h := st.last()
	h.print(t, string(bytes.Repeat([]byte("x"), ringSize*2))) // 输出超过缓冲容量，开头被裁掉
	time.Sleep(100 * time.Millisecond)

	// 新页面打开（没有偏移）：缓冲不完整，不能重放，应该重新 attach tmux
	o2 := open(t, m, st.start, "w", "", 0, false)
	if st.calls.Load() != 2 {
		t.Fatalf("应该重新连接一次主机，实际共 %d 次", st.calls.Load())
	}
	if o2.Session == o.Session || o.Session.State() != StateClosed {
		t.Fatal("旧会话应该被关闭并换成新的")
	}
	if !o2.Reset || len(o2.Backlog) != 0 {
		t.Fatal("新会话应该清屏，从空开始接收 tmux 的重画")
	}
}

func TestConcurrentOpenConnectsOnce(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	var calls atomic.Int32
	release := make(chan struct{})
	start := func(ctx context.Context, cols, rows int) (*Remote, error) {
		calls.Add(1)
		<-release // 模拟 SSH 握手要一会儿
		return newFakeHost().remote, nil
	}
	var wg sync.WaitGroup
	sessions := make([]*Session, 4)
	for i := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, err := m.Open(context.Background(), OpenRequest{Owner: 1, HostID: 1, Name: "main", Cols: 80, Rows: 24, Viewer: "v", Start: start})
			if err == nil {
				sessions[i] = o.Session
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("4 个窗口同时打开同一会话，应该只连一次主机，实际 %d 次", calls.Load())
	}
	for _, s := range sessions {
		if s == nil || s != sessions[0] {
			t.Fatal("所有窗口应该拿到同一个会话")
		}
	}
}

func TestExitEndsSession(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	st.last().exit <- 0
	ev := recvEvent(t, o.Sub)
	if ev.State != StateExited || ev.Code != 0 {
		t.Fatalf("应该收到正常退出事件: %+v", ev)
	}
	// 结束后再打开，应该新建会话
	open(t, m, st.start, "w", "", 0, false)
	if st.calls.Load() != 2 {
		t.Fatal("会话结束后再打开应该重新连接")
	}
}

func TestConnectionLost(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	st.last().remote.Close() // 模拟网络断开
	ev := recvEvent(t, o.Sub)
	if ev.State != StateLost && ev.State != StateClosed {
		t.Fatalf("连接断开应该收到 lost 事件: %+v", ev)
	}
}

func TestResizeOwnership(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	desk := open(t, m, st.start, "desk", "", 0, false)
	phone := open(t, m, st.start, "phone", "", 0, false)
	h := st.last()
	<-desk.Sub.Size // 丢掉打开时的初始通知
	<-phone.Sub.Size

	s := desk.Session
	s.Resize(desk.Sub, 200, 50, true) // 电脑打开时接管尺寸
	if got := <-h.sizes; got != [2]int{200, 50} {
		t.Fatalf("主机应该收到 200x50，得到 %v", got)
	}
	if n := <-phone.Sub.Size; n.Own || n.Cols != 200 {
		t.Fatalf("手机应该被告知 200 列、不归它管: %+v", n)
	}

	s.Resize(phone.Sub, 40, 30, false) // 手机只是窗口变了，不应该抢走尺寸
	select {
	case got := <-h.sizes:
		t.Fatalf("手机没有动手，不应该改变主机尺寸，却收到 %v", got)
	case <-time.After(50 * time.Millisecond):
	}
	if n := <-phone.Sub.Size; n.Own || n.Cols != 200 {
		t.Fatalf("手机应该仍然跟随 200 列: %+v", n)
	}

	s.Resize(phone.Sub, 40, 30, true) // 手机上按了键：接管
	if got := <-h.sizes; got != [2]int{40, 30} {
		t.Fatalf("手机接管后主机应该是 40x30，得到 %v", got)
	}
	if n := <-desk.Sub.Size; n.Own {
		t.Fatal("电脑应该被告知尺寸已经不归它管")
	}
}

func TestIdleReap(t *testing.T) {
	m := NewManager(time.Minute)
	defer m.Shutdown()
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	m.reapOnce(time.Now().Add(2 * time.Minute))
	if o.Session.State() != StateRunning {
		t.Fatal("有人在看的会话不应该被回收")
	}
	o.Session.Detach(o.Sub)
	m.reapOnce(time.Now().Add(2 * time.Minute))
	if o.Session.State() != StateClosed {
		t.Fatal("没人看超过时限的会话应该被关闭")
	}
	if m.Count() != 0 {
		t.Fatal("关闭的会话应该从表里移除")
	}
}

func TestShutdownRejectsNew(t *testing.T) {
	m := NewManager(time.Hour)
	st := &starter{}
	o := open(t, m, st.start, "w", "", 0, false)
	m.Shutdown()
	if ev := recvEvent(t, o.Sub); ev.State != StateClosed {
		t.Fatalf("停机时应该通知窗口: %+v", ev)
	}
	_, err := m.Open(context.Background(), OpenRequest{Owner: 1, HostID: 1, Name: "main", Viewer: "w", Start: st.start})
	if !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("停机后不应该再开新会话: %v", err)
	}
}
