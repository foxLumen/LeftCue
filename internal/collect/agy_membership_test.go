//go:build darwin || linux

package collect

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Run this test binary in place of both the CLI and its callback. The fake
// prompt accepts only an interrupt and has no access to a real account.
func TestMain(m *testing.M) {
	args := os.Args[1:]
	if len(args) == 3 && args[0] == "--agy-status" {
		AgyStatusLine(os.Stdin, args[1], args[2])
		return
	}
	if len(args) > 0 && args[0] == "usage" {
		os.Exit(9)
	}
	if len(args) > 0 && (args[0] == "--no-server" || args[0] == "--help" || args[0] == "help" || args[0] == "login") {
		os.Exit(mockAgyCLI(args))
	}
	os.Exit(m.Run())
}

func mockAgyCLI(args []string) int {
	home := os.Getenv("HOME")
	data, err := os.ReadFile(filepath.Join(home, "mock-mode"))
	if err != nil {
		return 2
	}
	mode := string(data)
	marker := filepath.Join(home, "temp-work")
	switch strings.Join(args, " ") {
	case "--help":
		fmt.Println("--no-server --settings")
		return 0
	case "help login":
		fmt.Println("--status Check current authentication status and exit (0 if signed in, 1 otherwise)")
		return 0
	case "login --status":
		email := "demo@example.invalid"
		if _, err := os.Stat(marker); mode == "changed" && err == nil {
			email = "elsewhere@example.invalid"
		}
		fmt.Println("Signed in as " + email + " (Google OAuth).")
		return 0
	}
	if len(args) != 3 || args[0] != "--no-server" || args[1] != "--settings" || os.Getenv("EXAMPLE_API_KEY") != "" || os.Getenv("TERM") != "xterm-256color" || strings.Contains(args[2], "@") {
		return 3
	}
	var options struct {
		TrustedWorkspaces []string
		StatusLine        struct {
			Type, Command string
			Enabled       bool
		}
	}
	dir, err := os.Getwd()
	if err != nil || json.Unmarshal([]byte(args[2]), &options) != nil || len(options.TrustedWorkspaces) != 1 || options.TrustedWorkspaces[0] != dir ||
		!options.StatusLine.Enabled || options.StatusLine.Type != "command" || filepath.Base(dir) != "work" {
		return 4
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0700 {
		return 5
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
		return 6
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	if os.WriteFile(marker, []byte(dir+"\n"+strconv.Itoa(os.Getpid())), 0600) != nil {
		return 7
	}
	if mode != "quiet" {
		for _, fields := range []string{
			`"plan_tier":"","quota":{}`,
			`"plan_tier":"Google AI Ultra"`,
			`"quota":{"gemini-weekly":{"remaining_fraction":0}}`,
		} {
			cmd := exec.Command("/bin/sh", "-c", options.StatusLine.Command)
			cmd.Stdin = strings.NewReader(`{"email":"Demo@example.invalid","unrelated":"ignore",` + fields + `}`)
			if err := cmd.Run(); err != nil {
				return 8
			}
		}
	}
	if mode == "early" {
		return 130
	}
	<-ch
	switch mode {
	case "cancel-exit":
		// A valid reading cannot survive cancellation during shutdown.
		signal.Ignore(syscall.SIGTERM)
		if os.WriteFile(filepath.Join(home, "stopping"), nil, 0600) != nil {
			return 9
		}
		time.Sleep(15 * time.Second)
		return 0
	case "slow":
		// The real CLI can spend several seconds shutting down its server
		// after delivering a complete status line.
		time.Sleep(5 * time.Second)
		return 0
	case "exit130":
		return 130
	case "signal":
		signal.Stop(ch)
		signal.Reset(os.Interrupt)
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		time.Sleep(200 * time.Millisecond)
		return 1
	case "crash":
		return 2
	}
	return 0
}

func TestAgyStatusIsolatedSession(t *testing.T) {
	for _, mode := range []string{"success", "slow", "cancel-exit", "exit130", "signal", "early", "crash", "changed", "quiet"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("EXAMPLE_API_KEY", "not-inherited")
			settings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
			const original = `{"statusLine":{"type":"command","command":"original-status-line"}}`
			if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settings, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			initial, err := os.Stat(settings)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "mock-mode"), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			// The race runtime otherwise sleeps for a second at the exit
			// of every mock CLI and callback, after handling Ctrl+C.
			mock := filepath.Join(home, "agy")
			if err := os.WriteFile(mock, []byte("#!/bin/sh\nexport GORACE=atexit_sleep_ms=0\nexec "+shellArgument(exe)+" \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			marker := filepath.Join(home, "temp-work")
			cancelled := make(chan time.Time, 1)
			if mode == "quiet" || mode == "cancel-exit" {
				trigger := marker
				if mode == "cancel-exit" {
					trigger = filepath.Join(home, "stopping")
				}
				go func() {
					for ctx.Err() == nil {
						if _, err := os.Stat(trigger); err == nil {
							cancelled <- time.Now()
							cancel()
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				}()
			}
			start := time.Now().Unix()
			var q Quota
			if mode == "success" {
				q, err = AntigravityQuotaFor(ctx, mock, "Demo@EXAMPLE.invalid")
			} else {
				q, err = AntigravityQuota(ctx, mock)
			}
			if mode == "cancel-exit" {
				select {
				case at := <-cancelled:
					if time.Since(at) > 4*time.Second {
						t.Fatal("cancel waited for the full shutdown grace period")
					}
				default:
					t.Fatal("cancel did not reach the shutdown path")
				}
			}
			if data, readErr := os.ReadFile(settings); readErr != nil || string(data) != original {
				t.Fatal("existing status line replaced")
			}
			if current, statErr := os.Stat(settings); statErr != nil || !current.ModTime().Equal(initial.ModTime()) {
				t.Fatal("original settings touched")
			}
			want := mode == "success" || mode == "slow" || mode == "exit130" || mode == "signal"
			if want && (err != nil || q.Tier != "ultra" || len(q.Limits) != 1 || q.Limits[0] != (Limit{Name: "Gemini · 每周", Left: 0}) ||
				q.Email != "demo@example.invalid" || q.ID != "agy-"+Hash("email", q.Email) || q.Partial || q.At < start ||
				q.TierAt < start || q.LimitsAt < start || q.LimitsSource != "agy-session") ||
				!want && (err == nil || q.ID != "" || q.Email != "" || q.Tier != "" || len(q.Limits) > 0) {
				t.Fatal(mode, err, q)
			}
			if mode == "early" && err != errAgyEarly || mode == "crash" && err != errAgyExit || mode == "changed" && err != errAgyLogin {
				t.Fatal("unexpected failure category", err)
			}
			b, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal("no isolated process")
			}
			dir, pidStr, _ := strings.Cut(string(b), "\n")
			if _, err = os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
				t.Fatal("temporary workspace still present")
			}
			pid, err := strconv.Atoi(pidStr)
			if err != nil || pid <= 1 || syscall.Kill(-pid, 0) != syscall.ESRCH {
				t.Fatal("private process group still alive")
			}
		})
	}
}

func TestAgyStatusFrames(t *testing.T) {
	const empty = `{"email":"demo@example.invalid"}`
	const tier = `{"email":"demo@example.invalid","plan_tier":"Ultra"}`
	const limits = `{"email":"Demo@example.invalid","quota":{"3p-weekly":{"remaining_fraction":1}}}`
	const ok = `{"email":"DEMO@example.invalid","product":"antigravity","plan_tier":"Google AI Ultra","quota":{"3p-weekly":{"remaining_fraction":1}}}`
	for _, tc := range []struct {
		name     string
		frames   []string
		accepted bool
	}{
		{"empty then known", []string{empty, empty, empty, empty, empty, ok, ok}, true},
		{"limits first", []string{limits, tier}, true},
		{"tier first", []string{tier, limits}, true},
		{"tier only", []string{tier}, false},
		{"limits only", []string{limits}, false},
		{"disabled after valid", []string{ok, `{"email":"demo@example.invalid","quota":{"3p-weekly":{"disabled":true,"remaining_fraction":1}}}`}, false},
		{"split identity", []string{limits, `{"email":"someone@example.invalid","plan_tier":"Ultra"}`}, false},
		{"empty after switch", []string{ok, `{"email":"someone@example.invalid"}`}, false},
		{"unknown", []string{empty}, false},
		{"mismatch", []string{ok, `{"email":"someone@example.invalid","plan_tier":"Ultra"}`}, false},
		{"tier changed", []string{ok, `{"email":"demo@example.invalid","plan_tier":"Pro"}`}, false},
		{"invalid", []string{`{"email":"demo@example.invalid","plan_tier":"Upgrade to Ultra"}`}, false},
		{"wrong product", []string{`{"email":"demo@example.invalid","product":"other","plan_tier":"Pro"}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp(membershipRoot(), "lc-agy-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			path := filepath.Join(dir, "plan.sock")
			r, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			salt := rand.Text()
			for _, frame := range tc.frames {
				AgyStatusLine(strings.NewReader(frame), path, salt)
			}
			limit := 150 * time.Millisecond
			if tc.accepted {
				limit = 2 * time.Second
			} else if tc.frames[0] == ok || tc.frames[0] == limits || tc.frames[0] == tier {
				// Longer than the confirmation window, so accepting a single
				// field, a disabled bucket or a conflicting frame would fail.
				limit = time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			got, err := awaitAgyStatus(ctx, r, Hash(salt, "demo@example.invalid"), make(chan struct{}))
			if tc.accepted && (err != nil || got.Tier != "ultra" || len(got.Limits) != 1 ||
				got.Limits[0] != (Limit{Name: "Claude / GPT · 每周", Left: 100})) || !tc.accepted && (err == nil || got.Tier != "" || len(got.Limits) != 0) {
				t.Fatal(tc.name, got, err)
			}
		})
	}
}

func TestAgyPrivateCallbackProjection(t *testing.T) {
	dir, err := os.MkdirTemp(membershipRoot(), "lc-agy-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "plan.sock")
	r, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	salt := rand.Text()
	const frame = `{"email":"Demo@example.invalid","plan_tier":"Google AI Pro","quota":{"gemini-5h":{"remaining_fraction":0}},
		"conversation_title":"private","transcript_path":"private","agent":{"name":"private"},"remaining_credits":7}`
	AgyStatusLine(strings.NewReader(frame), path, salt)
	if err := r.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var buf [1024]byte
	n, _, err := r.ReadFromUnix(buf[:])
	want := `{"digest":"` + Hash(salt, "demo@example.invalid") + `","tier":"pro","limits":[{"name":"Gemini · 5 小时","left":0,"reset":0}]}`
	if err != nil || string(buf[:n]) != want {
		t.Fatal("unexpected status-line payload")
	}
}
