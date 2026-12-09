//go:build !linux

package server

import (
	"context"
	"errors"
)

func (s *Server) ListenHandoffs(context.Context) (func(), error) {
	return nil, errors.New("主做自动交付需要 Linux 本地 Codex 后台")
}
