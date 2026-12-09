package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func (s *Server) ListenHandoffs(ctx context.Context) (func(), error) {
	path := s.cfg.HandoffSocket
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("主做交付套接字需要仅服务账号可访问的数据目录")
	}
	if previous, err := os.Lstat(path); err == nil {
		if previous.Mode()&os.ModeSocket == 0 || int(previous.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
			return nil, errors.New("主做交付套接字路径已被其他文件占用")
		}
		conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return nil, errors.New("主做交付套接字已启用")
		}
		current, statErr := os.Lstat(path)
		if !errors.Is(err, syscall.ECONNREFUSED) || statErr != nil || !os.SameFile(current, previous) {
			return nil, errors.New("无法恢复上次的主做交付套接字")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /handoffs", s.handleHandoff)
	httpServer := &http.Server{
		Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(base context.Context, conn net.Conn) context.Context {
			raw, err := conn.(*net.UnixConn).SyscallConn()
			if err != nil {
				return base
			}
			var cred *unix.Ucred
			err = raw.Control(func(fd uintptr) { cred, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
			if err != nil || cred == nil {
				return base
			}
			return context.WithValue(base, handoffPeerKey{}, handoffPeer{pid: int(cred.Pid), uid: cred.Uid})
		},
	}
	go func() {
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Printf("主做交付本地服务停止: %v", err)
		}
	}()
	return func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if httpServer.Shutdown(shutdown) != nil {
			httpServer.Close()
		}
	}, nil
}
