package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func handoff(args []string) error {
	flags := flag.NewFlagSet("handoff", flag.ContinueOnError)
	socket := flags.String("socket", "", "AgentGate 本机套接字")
	task := flags.Int64("task", 0, "任务 ID")
	after := flags.Int64("after", -1, "本轮起点事件 ID")
	proof := flags.String("proof", "", "任务交付凭证")
	responsesFile := flags.String("responses", "", "逐条评审回应的 JSON 文件")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*socket) || *task <= 0 || *after < 0 || len(*proof) != 43 || flags.NArg() != 0 {
		return errors.New("请使用任务页给出的主做交付命令")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	top, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return errors.New("交付命令需要在任务仓库里运行")
	}
	repo, err := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if err != nil {
		return errors.New("无法定位任务仓库")
	}
	sha, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return errors.New("请先保存 Git 提交，再运行交付命令")
	}
	revision := strings.TrimSpace(string(sha))
	request := map[string]any{"task": *task, "after": *after, "repo": repo, "revision": revision, "proof": *proof}
	if *responsesFile != "" {
		file, err := os.Open(*responsesFile)
		if err != nil {
			return fmt.Errorf("无法打开评审回应文件: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(file, (48<<10)+1))
		file.Close()
		if err != nil || len(data) > 48<<10 || !json.Valid(data) {
			return errors.New("逐条回应需使用不超过 48 KiB 的有效 JSON")
		}
		request["responses"] = json.RawMessage(data)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	var dialer net.Dialer
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", *socket)
		},
	}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agentgate.local/handoffs", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接 AgentGate 的主做交付服务")
	}
	defer resp.Body.Close()
	var result struct {
		ID    int64  `json:"id"`
		Error string `json:"error"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result)
	if err != nil || resp.StatusCode != http.StatusAccepted || result.ID == 0 {
		if result.Error == "" {
			return fmt.Errorf("AgentGate 未受理交付 (HTTP %d)", resp.StatusCode)
		}
		return errors.New(result.Error)
	}
	fmt.Printf("AgentGate 交付 %d 已受理，提交 %s。请到任务页查看实际自测和评审结果。\n", result.ID, revision)
	return nil
}
