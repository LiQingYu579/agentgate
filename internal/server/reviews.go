package server

import (
	"context"
	"errors"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

// RunReviews processes one authorized, submitted revision at a time.
func (s *Server) RunReviews(ctx context.Context) {
	runner := s.cfg.Reviewer
	if runner == nil {
		return
	}
	if err := s.store.ResetInterruptedReviews(ctx, s.cfg.ReviewOwner, runner.Repo); err != nil {
		s.log.Printf("无法恢复评审队列: %v", err)
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, err := s.store.ClaimReview(ctx, s.cfg.ReviewOwner, runner.Repo)
		if err == nil {
			deadline, cancel := context.WithTimeout(ctx, 5*time.Minute)
			result := runner.Run(deadline, job)
			cancel()
			saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.store.FinishReview(saveCtx, job.SubmissionID, result); err != nil {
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
