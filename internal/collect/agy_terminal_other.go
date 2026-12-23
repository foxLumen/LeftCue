//go:build !darwin && !linux

package collect

import (
	"context"
	"net"
)

func runAgyTerminal(context.Context, string, string, string, *net.UnixConn, string) (agyObservation, error) {
	return agyObservation{}, errAgyQuota
}
