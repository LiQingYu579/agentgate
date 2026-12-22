package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LiQingYu579/agentgate/internal/store"
)

func (s *Server) validateReviewComments(ctx context.Context, owner, task, submission int64, comments []store.ReviewComment) error {
	invalid := errors.New("逐行意见的内容、行号或引用版本不正确")
	if len(comments) > 12 {
		return errors.New("每轮最多加入 12 条逐行意见")
	}
	change, err := s.store.SubmittedChange(ctx, owner, task, submission)
	if err != nil {
		return err
	}
	runner := s.cfg.Reviewer
	if change.Repo != "" {
		runner = s.repoProject(change.Repo).Runner
	}
	if runner == nil || owner != s.cfg.ReviewOwner {
		return errors.New("这次交付没有可访问的评审仓库")
	}
	base := change.Base
	if base == "" {
		base, err = runner.ParentRevision(ctx, change.Revision)
		if err != nil {
			return invalid
		}
	}
	for i := range comments {
		c := &comments[i]
		c.Body = strings.TrimSpace(c.Body)
		if c.Body == "" || utf8.RuneCountInString(c.Body) > 500 || c.Path == "" || len(c.Path) > 4096 ||
			strings.ContainsRune(c.Path, 0) || c.Line < 1 || !gitRevision.MatchString(c.Revision) {
			return invalid
		}
		switch c.Side {
		case "submission":
			if c.Revision != change.Revision {
				return invalid
			}
		case "base":
			if c.Revision != base && c.Revision != change.Previous {
				return invalid
			}
		default:
			return invalid
		}
	}
	return nil
}

func (s *Server) handleReviewItemDecision(w http.ResponseWriter, r *http.Request, u *store.User) {
	taskID, ok := pathID(w, r)
	if !ok {
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("item"), 10, 64)
	var decision struct {
		SubmissionID int64 `json:"submission_id"`
		Resolved     *bool `json:"resolved"`
	}
	if err != nil || itemID <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的意见编号")
		return
	}
	if !readJSON(w, r, &decision) {
		return
	}
	if decision.SubmissionID <= 0 || decision.Resolved == nil {
		writeErr(w, http.StatusBadRequest, "请选择这条意见的确认状态")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.store.DecideReviewItem(ctx, u.ID, taskID, decision.SubmissionID, itemID, *decision.Resolved); err != nil {
		s.writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"resolved": *decision.Resolved})
}
