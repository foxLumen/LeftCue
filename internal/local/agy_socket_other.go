//go:build !darwin && !linux

package local

import (
	"context"
	"errors"
	"io"

	"leftcue/internal/collect"
)

func ForwardAgyStatus(string, io.Reader) {}

func ListenAgyStatus(context.Context, string, func(collect.Quota)) (func(), error) {
	return nil, errors.New("当前平台不支持 Antigravity 本机会话转发")
}
