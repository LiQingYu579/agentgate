package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
)

func (s *Server) handleSubmissionDiff(w http.ResponseWriter, r *http.Request, u *store.User) {
	taskID, ok := pathID(w, r)
	if !ok {
		return
	}
	submissionID, err := strconv.ParseInt(r.PathValue("submission"), 10, 64)
	if err != nil || submissionID < 1 {
		writeErr(w, http.StatusBadRequest, "无效的交付编号")
		return
	}
	change, err := s.store.SubmittedChange(r.Context(), u.ID, taskID, submissionID)
	if err != nil {
		s.writeTaskError(w, err)
		return
	}
	runner := s.cfg.Reviewer
	if change.Repo != "" {
		runner = s.repoProject(change.Repo).Runner
	}
	if runner == nil || u.ID != s.cfg.ReviewOwner {
		writeErr(w, http.StatusConflict, "这次交付没有可访问的评审仓库")
		return
	}
	var fileIndex *int
	if value := r.URL.Query().Get("file"); value != "" {
		index, err := strconv.Atoi(value)
		if err != nil || index < 0 {
			writeErr(w, http.StatusBadRequest, "无效的文件编号")
			return
		}
		fileIndex = &index
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	base := change.Base
	switch r.URL.Query().Get("compare") {
	case "", "base":
	case "previous":
		if change.Previous == "" {
			writeErr(w, http.StatusConflict, "没有上一轮交付可供比较")
			return
		}
		base = change.Previous
	default:
		writeErr(w, http.StatusBadRequest, "无效的比较范围")
		return
	}
	diff, err := runner.Changes(ctx, base, change.Revision, fileIndex)
	diff.Previous = change.Previous
	switch {
	case errors.Is(err, review.ErrDiffFile):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, review.ErrDiffUnavailable):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		s.log.Printf("无法读取交付 %d 的 Git 改动: %v", submissionID, err)
		writeErr(w, http.StatusBadGateway, "暂时无法读取 Git 改动，请重试")
	default:
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, http.StatusOK, diff)
	}
}
