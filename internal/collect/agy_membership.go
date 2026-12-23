package collect

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var errAgyExit = errors.New("临时会话未正常结束")
var errAgyFrame = errors.New("状态栏返回的账号或会员额度不一致")
var errAgyLogin = errors.New("登录账号与当前快照不一致")
var errAgyEarly = errors.New("未取得会员和额度时会话已退出")

func membershipRoot() string {
	if runtime.GOOS == "darwin" {
		return "/private/tmp"
	}
	return os.TempDir()
}

// AgyStatusLine runs in a short-lived child of the isolated CLI. Keep only a
// per-session digest, normalized tier and limits. Never forward raw status data.
func AgyStatusLine(input io.Reader, socket, salt string) {
	dir := filepath.Dir(socket)
	if filepath.Dir(dir) != membershipRoot() || !strings.HasPrefix(filepath.Base(dir), "lc-agy-") ||
		filepath.Base(socket) != "plan.sock" || len(salt) < 24 || len(salt) > 64 {
		return
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return
	}
	email, observation, err := readAgyStatus(input, time.Now())
	if err != nil {
		return
	}
	observation.Digest = Hash(salt, strings.ToLower(email))
	payload, err := json.Marshal(observation)
	if err != nil {
		return
	}
	addr := &net.UnixAddr{Name: socket, Net: "unixgram"}
	conn, err := net.DialUnix("unixgram", nil, addr)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	_, _ = conn.Write(payload)
}

func shellArgument(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func isolatedAgyStatus(ctx context.Context, command, helper, email string) (agyObservation, error) {
	root, err := os.MkdirTemp(membershipRoot(), "lc-agy-")
	if err != nil {
		return agyObservation{}, errAgyQuota
	}
	defer os.RemoveAll(root)
	work := filepath.Join(root, "work")
	if os.Mkdir(work, 0700) != nil {
		return agyObservation{}, errAgyQuota
	}
	socket := filepath.Join(root, "plan.sock")
	receiver, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		return agyObservation{}, errAgyQuota
	}
	defer receiver.Close()
	salt := rand.Text()
	callback := shellArgument(helper) + " --agy-status " + shellArgument(socket) + " " + shellArgument(salt)
	settings, err := json.Marshal(map[string]any{
		"statusLine":        map[string]any{"type": "command", "enabled": true, "command": callback},
		"trustedWorkspaces": []string{work},
	})
	if err != nil || ctx.Err() != nil {
		return agyObservation{}, errAgyQuota
	}
	return runAgyTerminal(ctx, command, work, string(settings), receiver, Hash(salt, strings.ToLower(email)))
}

// Verify the projection again at the private socket boundary. An unrelated
// field from another type of quota, including free-form labels, is invalid.
func (o agyObservation) valid(expected string, now time.Time) bool {
	if o.Digest != expected || agyTier(o.Tier) != o.Tier {
		return false
	}
	next := 0
	for _, l := range o.Limits {
		for next < len(agyPools) && agyPools[next].name != l.Name {
			next++
		}
		if next == len(agyPools) || l.Left < 0 || l.Left > 100 || !validAgyReset(l.Reset, now.Unix()) ||
			l != (Limit{Name: l.Name, Left: l.Left, Reset: l.Reset}) {
			return false
		}
		next++
	}
	return true
}

// Initialization may deliver the tier and limits in separate callbacks.
// Only combine frames from this invocation and this verified login. A new
// set of limits replaces the entire previous set, including disabled pools.
func awaitAgyStatus(ctx context.Context, receiver *net.UnixConn, expected string, exited <-chan struct{}) (agyObservation, error) {
	var candidate agyObservation
	var confirm time.Time
	var buf [1024]byte
	for {
		if ctx.Err() != nil {
			return agyObservation{}, ctx.Err()
		}
		select {
		case <-exited:
			return agyObservation{}, errAgyEarly
		default:
		}
		if !confirm.IsZero() && time.Now().After(confirm) {
			return candidate, nil
		}
		if err := receiver.SetReadDeadline(time.Now().Add(80 * time.Millisecond)); err != nil {
			return agyObservation{}, errAgyQuota
		}
		n, _, err := receiver.ReadFromUnix(buf[:])
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		var frame agyObservation
		if err != nil || n == len(buf) || json.Unmarshal(buf[:n], &frame) != nil || !frame.valid(expected, time.Now()) {
			return agyObservation{}, errAgyFrame
		}
		// Only accept the exact helper encoding. A missing percentage,
		// for example, cannot become a legitimate zero during decoding.
		if canonical, err := json.Marshal(frame); err != nil || !bytes.Equal(canonical, buf[:n]) {
			return agyObservation{}, errAgyFrame
		}
		if frame.Tier != "" {
			if candidate.Tier != "" && candidate.Tier != frame.Tier {
				return agyObservation{}, errAgyFrame
			}
			candidate.Tier = frame.Tier
		}
		if frame.Limits != nil && !slices.Equal(frame.Limits, candidate.Limits) {
			candidate.Limits = frame.Limits
			confirm = time.Time{}
		}
		if confirm.IsZero() && candidate.Tier != "" && len(candidate.Limits) > 0 {
			confirm = time.Now().Add(550 * time.Millisecond)
		}
	}
}
