package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

type mergeOffer struct {
	review.Preview
	Proof   string `json:"proof,omitempty"`
	Expires int64  `json:"expires,omitempty"`
	Blocked string `json:"blocked,omitempty"`
}

// A preview made before approval, for another task or before a gateway
// restart cannot authorize this write. Git state is checked again on use.
func (s *Server) mergeProof(owner int64, t store.Task, expires int64) string {
	mac := hmac.New(sha256.New, s.mergeKey[:])
	fmt.Fprintf(mac, "%d\n%d\n%d\n%d\n%s\n%s\n%s\n%d\n%s", owner, t.ID, *t.HostID, t.Latest.ID,
		s.repoProject(t.Workspace.Repo).id(), t.Target, t.Workspace.Base, expires, t.Latest.Revision)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) handleMerge(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Event    int64  `json:"event"`
		Revision string `json:"revision"`
		Target   string `json:"target"`
		Head     string `json:"head"`
		Expires  int64  `json:"expires"`
		Proof    string `json:"proof"`
		Confirm  bool   `json:"confirm"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	t, err := s.store.GetTask(r.Context(), u.ID, id)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	ws := t.Workspace
	if !req.Confirm || t.Latest == nil || t.Latest.Kind != "approved" || t.Latest.ID != req.Event || t.Latest.Revision != req.Revision ||
		ws == nil || ws.Target == "" || ws.Target != req.Target || ws.Base != req.Head || !s.repositoryMatches(ws) || !s.canHandoff(u.ID, t) ||
		req.Expires <= time.Now().Unix() || !hmac.Equal([]byte(req.Proof), []byte(s.mergeProof(u.ID, t, req.Expires))) {
		writeErr(w, 409, "请核对已通过的交付，重新预演后再确认合并。")
		return
	}
	reserved, err := s.store.EligibleMerge(r.Context(), u.ID, s.cfg.RelayHost, t, true)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if !reserved {
		writeErr(w, 409, "已受理合并或缺少本次交付的自测记录，请刷新任务。")
		return
	}
	// Once reserved, the mobile client going away must not cancel the Git write.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	work := s.taskWorktree(id, ws)
	attempted, mergeErr := s.taskRunner(ws).FastForward(ctx, work.Directory, work.Branch, ws.Base, ws.Target, req.Revision)
	issue := ""
	if mergeErr != nil {
		issue = mergeErr.Error()
	}
	save, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err = s.store.RecordMerge(save, req.Event, attempted, issue); err != nil {
		s.log.Printf("无法写入任务 %d 的合并回执 %v", id, err)
		writeErr(w, 500, "未能保存合并结果，请在电脑核对分支，勿重复操作。")
		return
	}
	if mergeErr != nil {
		writeErr(w, 409, issue)
		return
	}
	writeJSON(w, 202, map[string]bool{"merged": true})
}
