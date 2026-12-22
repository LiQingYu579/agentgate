package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LiQingYu579/agentgate/internal/review"
	"github.com/LiQingYu579/agentgate/internal/store"
	"github.com/LiQingYu579/agentgate/internal/vault"
)

const backupHeader = "AgentGate backup v1\n"
const snapshotLimit = 128 << 20

func maintenance(args []string) error {
	if len(args) == 0 || len(args) != map[string]int{"doctor": 1, "backup": 2, "verify-backup": 2, "restore": 3}[args[0]] {
		return errors.New("用法: agentgate doctor | backup 文件 | verify-backup 文件 | restore 文件 新数据目录")
	}
	key, err := vault.ParseKey(os.Getenv("AG_MASTER_KEY"))
	if err != nil {
		return fmt.Errorf("检查 AG_MASTER_KEY: %w", err)
	}
	v, err := vault.New(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	data, err := filepath.Abs(env("AG_DATA_DIR", "./data"))
	if err != nil {
		return err
	}
	src := filepath.Join(data, "agentgate.db")
	var info store.SnapshotInfo
	if args[0] == "doctor" {
		info, err = store.Inspect(ctx, src, v, false)
		if err == nil {
			err = checkWorkspaces(ctx, data, info.Workspaces)
		}
	} else {
		info, err = transfer(ctx, args, v, key, src)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s 成功。用户 %d，主机 %d，任务 %d，事件 %d，评审 %d，归档 %d，工作目录记录 %d，已解密凭据 %d。\n", args[0], info.Users, info.Hosts, info.Tasks, info.Events, info.Reviews, info.Archives, len(info.Workspaces), info.Secrets)
	if info.Secrets == 0 {
		fmt.Println("尚无加密凭据可核对原主密钥。")
	}
	if args[0] != "doctor" {
		fmt.Println("仅含数据库。请另存主密钥、配置、Git 仓库和工作目录。恢复后请重新登录和订阅通知。")
	}
	return nil
}

func transfer(ctx context.Context, args []string, v *vault.Vault, key []byte, src string) (store.SnapshotInfo, error) {
	var info store.SnapshotInfo
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(backupHeader))
	cipher, err := vault.New(mac.Sum(nil))
	if err != nil {
		return info, err
	}
	tmp, err := os.MkdirTemp("", "agentgate-snapshot-")
	if err != nil {
		return info, err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "agentgate.db")
	header := []byte(backupHeader)
	if args[0] == "backup" {
		if err := store.Snapshot(ctx, src, path); err != nil {
			return info, err
		}
		info, err = store.Inspect(ctx, path, v, true)
		if err != nil {
			return info, err
		}
		plain, err := boundedRead(path, snapshotLimit)
		if err != nil {
			return info, err
		}
		blob, err := cipher.Seal(plain, header)
		if err != nil {
			return info, err
		}
		return info, publish(args[1], append(header, blob...))
	}
	blob, err := boundedRead(args[1], snapshotLimit+len(header)+28) // AES-GCM nonce and tag
	if err != nil {
		return info, err
	}
	sealed, ok := bytes.CutPrefix(blob, header)
	if !ok {
		return info, errors.New("备份格式或版本不支持")
	}
	plain, err := cipher.Open(sealed, header)
	if err != nil {
		return info, err
	}
	if err := os.WriteFile(path, plain, 0600); err != nil {
		return info, err
	}
	info, err = store.Inspect(ctx, path, v, true)
	if err != nil || args[0] == "verify-backup" {
		return info, err
	}
	dest, err := filepath.Abs(args[2])
	if err != nil {
		return info, err
	}
	if strings.ContainsAny(dest, "?#%") {
		return info, errors.New("恢复路径含 SQLite URI 特殊字符")
	}
	if err := os.Mkdir(dest, 0700); err != nil {
		return info, fmt.Errorf("恢复需要全新的数据目录: %w", err)
	}
	return info, publish(filepath.Join(dest, "agentgate.db"), plain)
}

func boundedRead(path string, limit int) ([]byte, error) {
	stat, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > int64(limit) {
		return nil, errors.New("需要常规文件，数据库快照上限为 128 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if len(b) > limit {
		return nil, errors.New("文件过大")
	}
	return b, err
}

// Link publishes a fully written file atomically without replacing a previous backup.
func publish(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".agentgate-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func checkWorkspaces(ctx context.Context, data string, work []store.SnapshotWorkspace) error {
	var problems []error
	for _, w := range work {
		if err := checkWorkspace(ctx, data, w); err != nil {
			problems = append(problems, fmt.Errorf("任务 #%d: %w", w.ID, err))
		}
	}
	return errors.Join(problems...)
}

func checkWorkspace(ctx context.Context, data string, w store.SnapshotWorkspace) error {
	r := review.Runner{Repo: w.Repo}
	if !filepath.IsAbs(w.Repo) || !r.HasRevision(ctx, w.Base) || (w.Revision != "" && !r.HasRevision(ctx, w.Revision)) {
		return errors.New("原仓库、起点或最近交付提交不可用")
	}
	if w.Target != "" {
		if _, err := r.Target(ctx, w.Target); err != nil {
			return err
		}
	}
	name := fmt.Sprintf("task-%d", w.ID)
	if err := r.CheckTaskBranch(ctx, "agentgate/"+name, w.Base, w.Revision); err != nil {
		return err
	}
	if w.Cleaned {
		return nil
	}
	_, err := r.WorktreeHead(ctx, filepath.Join(data, "worktrees", name), "agentgate/"+name, w.Base)
	return err
}
