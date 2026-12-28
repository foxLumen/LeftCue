//go:build darwin || linux

package collect

import (
	"context"
	"io"
	"net"
	"os/exec"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// StartWithSize uses setsid and a new controlling terminal. Only this private
// terminal receives Ctrl+C. No prompts, confirmations or responses are sent.
func runAgyTerminal(ctx context.Context, command, work, settings string, receiver *net.UnixConn, expected string) (agyObservation, error) {
	cmd := exec.Command(command, "--no-server", "--settings", settings)
	cmd.Dir = work
	cmd.Env = append(agyEnv(), "TERM=xterm-256color")
	term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 42, Cols: 160})
	if err != nil {
		return agyObservation{}, errAgyQuota
	}
	// The embedded server and any in-flight status-line helper belong to
	// this newly created group. A cancelled launcher may exit first.
	defer cleanupTerminalGroup(cmd.Process.Pid)
	defer term.Close()
	go func() { _, _ = io.Copy(io.Discard, term) }()
	done := make(chan struct{})
	var exitErr error
	go func() { exitErr = cmd.Wait(); close(done) }()
	read, cancel := context.WithTimeout(ctx, 22*time.Second)
	reading, err := awaitAgyStatus(read, receiver, expected, done)
	cancel()
	// Reap the child even on cancellation. A timed-out subprocess may have
	// helpers. Its private process group cannot include any existing session.
	wait := func(d time.Duration, stop <-chan struct{}) bool {
		select {
		case <-done:
			return true
		case <-stop:
			return false
		case <-time.After(d):
			return false
		}
	}
	// A complete status line can arrive well before the embedded server
	// finishes shutting down. Give that session time to exit normally
	// within the existing query budget. Never accept a forced exit.
	graceAfterInterrupt := 3 * time.Second
	if err == nil {
		graceAfterInterrupt = 11 * time.Second
	}
	interrupted := false
	for _, grace := range []time.Duration{1200 * time.Millisecond, graceAfterInterrupt} {
		select {
		case <-done:
		default:
			n, writeErr := term.Write([]byte{3})
			interrupted = interrupted || n == 1 && writeErr == nil
		}
		if wait(grace, ctx.Done()) {
			if err != nil {
				return agyObservation{}, err
			}
			if ctx.Err() != nil || !interrupted || !agyInterruptedCleanly(exitErr) {
				return agyObservation{}, errAgyExit
			}
			return reading, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	if !wait(900*time.Millisecond, nil) {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-done
	}
	return agyObservation{}, errAgyExit
}

// Called only after our own Ctrl+C and before any forced termination.
// An interactive program can report the interrupt directly or via its shell.
func agyInterruptedCleanly(err error) bool {
	if err == nil {
		return true
	}
	exited, ok := err.(*exec.ExitError)
	if !ok {
		return false
	}
	status, ok := exited.Sys().(syscall.WaitStatus)
	return ok && (status.Signaled() && status.Signal() == syscall.SIGINT || status.Exited() && status.ExitStatus() == 130)
}

func cleanupTerminalGroup(pid int) {
	if pid <= 1 || syscall.Kill(-pid, 0) != nil {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	for i := 0; i < 10; i++ {
		if syscall.Kill(-pid, 0) != nil {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
