package term

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/LiQingYu579/agentgate/internal/attention"
)

// ObserveFunc monitors a logical tmux session separately from the interactive PTY.
type ObserveFunc func(context.Context, func([]attention.Item))

type attentionWatch struct {
	owner, hostID    int64
	name             string
	taskID           int64
	role             string
	cancel           context.CancelFunc
	awaitingReattach time.Time // guarded by Manager.mu
	mu               sync.Mutex
	items            []attention.Item
}

type WaitingItem struct {
	HostID  int64  `json:"host_id"`
	Session string `json:"session"`
	TaskID  int64  `json:"task_id,omitempty"`
	Role    string `json:"role,omitempty"`
	key     string
	attention.Item
}

// ensureWatch and stopWatch require the manager lock.
func (m *Manager) ensureWatch(key string, req OpenRequest) {
	if watch := m.watches[key]; watch != nil {
		watch.awaitingReattach = time.Time{}
		return
	}
	if req.Observe == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	watch := &attentionWatch{owner: req.Owner, hostID: req.HostID, name: req.Name, taskID: req.TaskID, role: req.Role, cancel: cancel}
	m.watches[key] = watch
	go func() {
		defer cancel()
		req.Observe(ctx, func(items []attention.Item) {
			watch.mu.Lock()
			previous := watch.items
			watch.items = items
			watch.mu.Unlock()
			if req.NotifyWaiting != nil && ctx.Err() == nil {
				for _, item := range items {
					if !containsWaiting(previous, item) {
						req.NotifyWaiting(watch.waitingItem(key, item))
					}
				}
			}
		})
		m.mu.Lock()
		if m.watches[key] == watch {
			delete(m.watches, key)
		}
		m.mu.Unlock()
	}()
}

func (w *attentionWatch) waitingItem(key string, item attention.Item) WaitingItem {
	return WaitingItem{HostID: w.hostID, Session: w.name, TaskID: w.taskID, Role: w.role, key: key, Item: item}
}

func containsWaiting(items []attention.Item, target attention.Item) bool {
	for _, item := range items {
		if item.Pane == target.Pane && item.Kind == target.Kind && item.Since.Equal(target.Since) {
			return true
		}
	}
	return false
}

func (m *Manager) StillWaiting(owner int64, item WaitingItem) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := item.key
	if key == "" {
		key = sessionKey(owner, item.HostID, item.Session)
	}
	watch := m.watches[key]
	if watch == nil || watch.owner != owner {
		return false
	}
	watch.mu.Lock()
	defer watch.mu.Unlock()
	return containsWaiting(watch.items, item.Item)
}

func (m *Manager) stopWatch(key string) {
	if watch := m.watches[key]; watch != nil {
		delete(m.watches, key)
		watch.cancel()
	}
}

func (m *Manager) Waiting(owner int64) []WaitingItem {
	m.mu.Lock()
	defer m.mu.Unlock()
	waiting := make([]WaitingItem, 0)
	for key, watch := range m.watches {
		if watch.owner != owner {
			continue
		}
		watch.mu.Lock()
		for _, item := range watch.items {
			waiting = append(waiting, watch.waitingItem(key, item))
		}
		watch.mu.Unlock()
	}
	sort.Slice(waiting, func(i, j int) bool {
		a, b := waiting[i], waiting[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.Before(b.Since)
		}
		if a.HostID != b.HostID {
			return a.HostID < b.HostID
		}
		if a.Session != b.Session {
			return a.Session < b.Session
		}
		return a.Pane < b.Pane
	})
	return waiting
}
