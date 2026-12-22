package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

// RunReviews processes one authorized, submitted revision at a time.
func (s *Server) RunReviews(ctx context.Context) {
	repos := s.repoPaths()
	if len(repos) == 0 {
		return
	}
	if err := s.store.ResetInterruptedReviews(ctx, s.cfg.ReviewOwner, repos...); err != nil {
		s.log.Printf("无法恢复评审队列: %v", err)
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, err := s.store.ClaimReview(ctx, s.cfg.ReviewOwner, repos...)
		if err == nil {
			runner := s.repoProject(job.Repo).Runner
			deadline, cancel := context.WithTimeout(ctx, 5*time.Minute)
			items, err := s.store.ReviewItems(deadline, s.cfg.ReviewOwner, job.TaskID, job.SubmissionID)
			if err != nil {
				s.log.Printf("无法读取交付 %d 的逐行意见: %v", job.SubmissionID, err)
			}
			var contextNotes strings.Builder
			for _, item := range items {
				if item.ResolvedBy == 0 {
					fmt.Fprintf(&contextNotes, "\n#%d %q:%d (%s)\n%s\n主做回应状态：%s。说明：%s\n",
						item.ID, item.Path, item.Line, item.Revision, item.Body, item.ReplyStatus, item.ReplyNote)
				}
			}
			if contextNotes.Len() > 0 {
				job.Note += "\n\n请结合以下待复审意见独立核对本次交付：" + contextNotes.String()
			}
			result := store.TaskReview{State: "failed", Error: "无法核对逐行意见，请手动评审。"}
			if err == nil {
				result = runner.RunSelected(deadline, job)
			}
			var host int64
			if deadline.Err() == nil && s.cfg.Relay != nil && s.cfg.RelayOwner == s.cfg.ReviewOwner && s.cfg.HandoffPlan != nil {
				host = s.cfg.RelayHost
			}
			cancel()
			saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.store.CompleteReview(saveCtx, s.cfg.ReviewOwner, host, runner.Repo, job, result); err != nil {
				s.log.Printf("无法保存评审 %d: %v", job.SubmissionID, err)
			}
			saveCancel()
			continue
		}
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Printf("无法读取评审队列: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) handleStopRework(w http.ResponseWriter, r *http.Request, u *store.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.StopRework(r.Context(), u.ID, id); err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": true})
}
