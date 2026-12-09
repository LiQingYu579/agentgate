package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/LiQingYu579/agentgate/internal/store"
)

func (s *Server) canRelay(owner int64, task store.Task) bool {
	return s.cfg.Relay != nil && owner == s.cfg.RelayOwner && task.HostID != nil && *task.HostID == s.cfg.RelayHost
}

func (s *Server) RunDeliveries(ctx context.Context) {
	if err := s.store.RecoverDeliveries(ctx); err != nil {
		s.log.Printf("无法恢复投递队列: %v", err)
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		job, err := s.store.NextDelivery(ctx, s.cfg.RelayOwner, s.cfg.RelayHost)
		if err == nil {
			s.deliver(ctx, job)
		} else if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Printf("无法读取投递队列: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) deliver(ctx context.Context, job store.DeliveryJob) {
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	target, err := s.cfg.Relay.Resolve(deadline, job.Lead.Name, job.Lead.Identity)
	state, detail, turn := "pending", "等待原主做对话接回", ""
	from := "pending"
	if err == nil && target.Thread == job.Thread {
		repo := ""
		if s.cfg.Reviewer != nil && s.cfg.ReviewOwner == s.cfg.RelayOwner {
			repo = fmt.Sprintf("本任务配置的评审仓库为 %s。\n", s.cfg.Reviewer.Repo)
		}
		message := fmt.Sprintf("AgentGate 评审发回修改。\n被评审的 Git 提交 %s。\n%s先核对仓库和提交，再按意见修改并运行相关测试。报告实际结果和新提交。\n\n评审意见\n%s",
			job.Revision, repo, job.Note)
		if s.cfg.HandoffPlan != nil {
			message += "\n\n如果本轮确实修改并创建了新提交，完成后运行以下交付命令。AgentGate 将自测该提交并派发复核。\n" + s.handoffCommand(job.TaskID, job.EventID, job.Lead.Identity)
		}
		state, detail, turn = s.cfg.Relay.Deliver(deadline, target, message, func() bool {
			current, err := s.cfg.Relay.Resolve(deadline, job.Lead.Name, job.Lead.Identity)
			if err != nil || current != target {
				return false
			}
			claimed, err := s.store.SetDelivery(deadline, job.EventID, "pending", "sending", "", "")
			if err != nil {
				s.log.Printf("无法认领投递 %d: %v", job.EventID, err)
			}
			if claimed {
				from = "sending"
			}
			return claimed
		})
	}
	if state == "" {
		return
	}
	save, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := s.store.SetDelivery(save, job.EventID, from, state, detail, turn); err != nil {
		s.log.Printf("无法保存投递 %d: %v", job.EventID, err)
	}
}
