//go:build darwin || linux

package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"leftcue/internal/collect"
)

var errAgySocket = errors.New("Antigravity 本机会话转发不可用")
var agyDigest = regexp.MustCompile(`^agy-[0-9a-f]{32}$`)

const agyPacketMax = 1024

// Keep this wire format independent of Quota. Adding an account field to
// Quota or Limit must never expose it to a status-line listener.
type agyPacket struct {
	ID, Tier string
	At       int64
	Limits   []agyWindow
}

type agyWindow struct {
	Name  string
	Left  float64
	Reset int64
}

func (p agyPacket) valid(now int64) bool {
	if !agyDigest.MatchString(p.ID) || p.At > now || p.At < now-10 || len(p.Limits) < 1 || len(p.Limits) > 5 {
		return false
	}
	switch p.Tier {
	case "free", "plus", "pro", "ultra":
	default:
		return false
	}
	seen := make(map[string]bool)
	for _, l := range p.Limits {
		switch l.Name {
		case "Gemini · 5 小时", "Gemini · 每周", "Gemini Argon · 每周", "Claude / GPT · 5 小时", "Claude / GPT · 每周":
		default:
			return false
		}
		if seen[l.Name] || l.Left < 0 || l.Left > 100 || l.Reset != 0 && (l.Reset <= now || l.Reset > p.At+8*86400) {
			return false
		}
		seen[l.Name] = true
	}
	return true
}

func decodeAgyPacket(data []byte, now int64) (collect.Quota, bool) {
	var p agyPacket
	if len(data) > agyPacketMax || json.Unmarshal(data, &p) != nil || !p.valid(now) {
		return collect.Quota{}, false
	}
	// The paired helper always emits canonical JSON. This also rejects
	// unknown / duplicate keys, nulls and missing explicit zero values.
	if encoded, err := json.Marshal(p); err != nil || !bytes.Equal(encoded, data) {
		return collect.Quota{}, false
	}
	q := collect.Quota{
		ID: p.ID, Source: "agy", Provider: "Google", At: p.At,
		Tier: p.Tier, TierAt: p.At, LimitsAt: p.At, LimitsSource: "agy-passive",
	}
	for _, l := range p.Limits {
		q.Limits = append(q.Limits, collect.Limit{Name: l.Name, Left: l.Left, Reset: l.Reset})
	}
	return q, true
}

// Both processes use the same canonical data directory. macOS limits the
// entire socket name to 103 bytes. Leave the lock in the private data
// directory even if the socket needs its own short, owner-only directory.
func agyPaths(dir string) (guard, path string, err error) {
	if dir == "" {
		return "", "", errAgySocket
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", "", errAgySocket
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return "", "", errAgySocket
	}
	guard = filepath.Join(base, ".agy")
	path = filepath.Join(guard, "status.sock")
	if len(path) > 103 {
		path = filepath.Join("/tmp", "leftcue-agy-"+collect.Hash(base), "status.sock")
	}
	return guard, path, nil
}

func agyOwned(path string, kind, perm os.FileMode) os.FileInfo {
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Type() != kind || info.Mode().Perm() != perm ||
		info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil
	}
	return info
}

func agyPrivateDir(path string) os.FileInfo {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return nil
	}
	return agyOwned(path, os.ModeDir, 0700)
}

// ForwardAgyStatus is the opt-in helper. No local service means no writes,
// no backlog and no need to inspect the status-line input.
func ForwardAgyStatus(dir string, in io.Reader) {
	guard, path, err := agyPaths(dir)
	if err != nil || agyOwned(guard, os.ModeDir, 0700) == nil ||
		agyOwned(filepath.Dir(path), os.ModeDir, 0700) == nil || agyOwned(path, os.ModeSocket, 0600) == nil {
		return
	}
	q, err := collect.ParseAgyStatus(in, time.Now())
	if err != nil || q.Email == "" || q.ID != "agy-"+collect.Hash("email", strings.ToLower(q.Email)) {
		return
	}
	p := agyPacket{ID: q.ID, Tier: q.Tier, At: q.At}
	for _, l := range q.Limits {
		p.Limits = append(p.Limits, agyWindow{l.Name, l.Left, l.Reset})
	}
	if !p.valid(time.Now().Unix()) {
		return
	}
	data, err := json.Marshal(p)
	if err != nil || len(data) > agyPacketMax {
		return
	}
	conn, err := net.DialTimeout("unixgram", path, 50*time.Millisecond)
	if err != nil {
		return
	}
	defer conn.Close()
	if conn.SetWriteDeadline(time.Now().Add(50*time.Millisecond)) == nil {
		_, _ = conn.Write(data)
	}
}

func removeAgyPath(path string, original os.FileInfo) {
	if current, err := os.Lstat(path); err == nil && current.Mode().Type() == original.Mode().Type() && os.SameFile(current, original) {
		_ = os.Remove(path)
	}
}

// Bind under an exclusive directory lock. Recover only this user's
// abandoned datagram socket, never a live peer or a replacement file.
func bindAgySocket(path string) (*net.UnixConn, os.FileInfo, error) {
	if old := agyOwned(path, os.ModeSocket, 0600); old != nil {
		probe, err := net.DialTimeout("unixgram", path, 50*time.Millisecond)
		if err == nil {
			probe.Close()
			return nil, nil, errAgySocket
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, nil, errAgySocket
		}
		removeAgyPath(path, old)
	}
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return nil, nil, errAgySocket
	}
	bound, err := os.Lstat(path)
	if err != nil || bound.Mode().Type() != os.ModeSocket {
		conn.Close()
		return nil, nil, errAgySocket
	}
	if os.Chmod(path, 0600) != nil || !os.SameFile(bound, agyOwned(path, os.ModeSocket, 0600)) {
		conn.Close()
		removeAgyPath(path, bound)
		return nil, nil, errAgySocket
	}
	return conn, bound, nil
}

// ListenAgyStatus accepts only local observations. The caller must match
// their digest to an already verified login before updating any account.
func ListenAgyStatus(ctx context.Context, dir string, apply func(collect.Quota)) (func(), error) {
	guard, path, err := agyPaths(dir)
	if err != nil || ctx.Err() != nil || apply == nil {
		return nil, errAgySocket
	}
	private := agyPrivateDir(guard)
	if private == nil {
		return nil, errAgySocket
	}
	lock, err := os.OpenFile(guard, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errAgySocket
	}
	if locked, err := lock.Stat(); err != nil || !os.SameFile(locked, private) ||
		syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()
		return nil, errAgySocket
	}
	root := filepath.Dir(path)
	if root != guard {
		private = agyPrivateDir(root)
		if private == nil {
			lock.Close()
			return nil, errAgySocket
		}
	}
	conn, socket, err := bindAgySocket(path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	interrupt := context.AfterFunc(ctx, func() { conn.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer lock.Close()
		if root != guard {
			defer removeAgyPath(root, private)
		}
		defer removeAgyPath(path, socket)
		defer conn.Close()
		defer cancel()
		defer interrupt()
		var buf [agyPacketMax + 1]byte
		for ctx.Err() == nil {
			n, err := conn.Read(buf[:])
			if err != nil {
				return
			}
			if q, ok := decodeAgyPacket(buf[:n], time.Now().Unix()); ok && ctx.Err() == nil {
				apply(q)
			}
		}
	}()
	return func() { cancel(); <-done }, nil
}
