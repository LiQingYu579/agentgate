package term

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LiQingYu579/agentgate/internal/attention"
)

func TestWaitingSurvivesViewerDetachAndScreenRefresh(t *testing.T) {
	m := NewManager(time.Hour)
	defer m.Shutdown()
	st := &starter{}
	ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
	defer stop()
	updates := make(chan func([]attention.Item), 1)
	var observers atomic.Int32
	req := OpenRequest{Owner: 1, HostID: 2, Name: "main", Cols: 80, Rows: 24, Viewer: "first", Start: st.start,
		Observe: func(ctx context.Context, publish func([]attention.Item)) {
			observers.Add(1)
			updates <- publish
			<-ctx.Done()
		}}
	first, err := m.Open(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var publish func([]attention.Item)
	select {
	case publish = <-updates:
	case <-ctx.Done():
		t.Fatal("observer did not start")
	}
	publish([]attention.Item{{Pane: "%0", Kind: "question", Since: time.Now()}})
	first.Session.Detach(first.Sub)
	if len(m.Waiting(1)) != 1 || len(m.Waiting(2)) != 0 {
		t.Fatal("owner isolation or detached watch failed")
	}
	st.last().print(t, strings.Repeat("x", replayMax+1))
	waitEnd(t, first.Session, replayMax+1)
	req.Viewer = "second"
	second, err := m.Open(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Session == first.Session || len(m.Waiting(1)) != 1 || observers.Load() != 1 {
		t.Fatal("PTY refresh also reset the waiting state")
	}
	publish(nil)
	if len(m.Waiting(1)) != 0 {
		t.Fatal("answer did not clear the reminder")
	}
	publish([]attention.Item{{Pane: "%0", Kind: "permission", Since: time.Now()}})
	m.CloseHost(1, 2, "test")
	if len(m.Waiting(1)) != 0 {
		t.Fatal("closing the host left a reminder")
	}
}
