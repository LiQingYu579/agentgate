package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	state, detail, turn := "pending", "等待原主做对话接回", ""
	from := "pending"
	dir := job.Repo
	workspace := s.taskWorktree(job.TaskID, job.Workspace)
	if workspace != nil {
		dir = workspace.Directory
	}
	if job.Dispatch && (s.cfg.HandoffPlan == nil || s.cfg.Reviewer == nil || job.Repo != s.cfg.Reviewer.Repo) {
		state, detail = "failed", "派工仓库配置已变化，请核对任务后重新派工"
	} else if workspace != nil {
		if !s.repositoryMatches(job.Workspace) || s.cfg.HandoffPlan == nil {
			state, detail = "failed", "原任务的独立工作目录配置不可用"
		} else if _, err := s.cfg.Reviewer.WorktreeHead(deadline, dir, workspace.Branch, workspace.Base); err != nil {
			state, detail = "failed", err.Error()
		}
	}
	if state == "pending" {
		target, err := s.cfg.Relay.Resolve(deadline, job.Lead.Name, job.Lead.Identity)
		if err == nil && target.Thread == job.Thread {
			var items []store.TaskReviewItem
			if !job.Dispatch {
				items, err = s.store.ReviewItems(deadline, s.cfg.RelayOwner, job.TaskID, 0)
				if err != nil {
					s.log.Printf("无法读取任务 %d 的逐行意见: %v", job.TaskID, err)
					return
				}
			}
			state, detail, turn = s.cfg.Relay.Deliver(deadline, target, s.deliveryPrompt(job, dir, items), dir, func() bool {
				current, err := s.cfg.Relay.Resolve(deadline, job.Lead.Name, job.Lead.Identity)
				if err != nil || current != target {
					return false
				}
				claimed, err := s.store.SetDelivery(deadline, job, "pending", "sending", "", "")
				if err != nil {
					s.log.Printf("无法认领任务 %d 的投递: %v", job.TaskID, err)
				}
				if claimed {
					from = "sending"
				}
				return claimed
			})
		}
	}
	if state == "" {
		return
	}
	save, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := s.store.SetDelivery(save, job, from, state, detail, turn); err != nil {
		s.log.Printf("无法保存任务 %d 的投递: %v", job.TaskID, err)
	}
}

func (s *Server) deliveryPrompt(job store.DeliveryJob, dir string, items []store.TaskReviewItem) string {
	if job.Dispatch {
		return fmt.Sprintf("AgentGate 主做任务 %d「%s」。\n工作仓库 %s。请在此仓库完成下面的要求。\n\n任务要求\n%s\n\n完成代码改动、自测并创建本地 Git 提交后，运行以下交付命令。AgentGate 将检查这个提交并交给独立评审。\n%s",
			job.TaskID, job.Title, dir, job.Note, s.handoffCommand(job.TaskID, 0, job.Lead.Identity, job.Workspace))
	}
	repo := ""
	if job.Workspace != nil {
		repo = fmt.Sprintf("请在本任务独立工作目录 %s 中修改，继续使用该任务的 Git 分支。\n", dir)
	} else if s.cfg.Reviewer != nil && s.cfg.ReviewOwner == s.cfg.RelayOwner {
		repo = fmt.Sprintf("本任务配置的评审仓库为 %s。\n", s.cfg.Reviewer.Repo)
	}
	message := fmt.Sprintf("AgentGate 评审发回修改。\n被评审的 Git 提交 %s。\n%s先核对仓库和提交，再按意见修改并运行相关测试。报告实际结果和新提交。\n\n评审意见\n%s",
		job.Revision, repo, job.Note)
	var pending strings.Builder
	var firstID int64
	for _, item := range items {
		if item.ResolvedBy != 0 {
			continue
		}
		fmt.Fprintf(&pending, "\n#%d %q:%d (%s)\n%s\n", item.ID, item.Path, item.Line, item.Revision, item.Body)
		if firstID == 0 {
			firstID = item.ID
		}
	}
	if firstID != 0 {
		message += "\n\n需要逐条回应的意见：" + pending.String()
	}
	if s.cfg.HandoffPlan != nil {
		message += "\n\n如果本轮确实修改并创建了新提交，完成后运行以下交付命令。AgentGate 将自测该提交并派发复核。\n" + s.handoffCommand(job.TaskID, job.ID, job.Lead.Identity, job.Workspace)
		if firstID != 0 {
			message += fmt.Sprintf("\n请在临时目录写一个 JSON 数组，为上面每条意见提供一条回应。例如 [{\"item_id\":%d,\"status\":\"addressed\",\"note\":\"改动位置及说明\"}]。status 可用 addressed（已处理）、open（未处理）、disagrees（不同意，请说明理由）。在交付命令末尾追加 --responses 及该 JSON 文件路径。", firstID)
		}
	}
	return message
}
