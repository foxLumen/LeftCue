package web

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWalletAuthRejectsUnsafeAlias(t *testing.T) {
	for _, alias := range []string{"", "  ", "a\nb", "a\x00", "a\u202eb", "a\u2028b", strings.Repeat("a", 65)} {
		if validWalletAlias(alias) {
			t.Fatal("unsafe alias accepted")
		}
	}
	if !validWalletAlias("测试卡 01") {
		t.Fatal("valid label rejected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if k, err := PromptDeepSeek(ctx, "测试卡"); err == nil || k != nil {
		t.Fatal("canceled prompt")
	}
	if assets, err := Assets(); err == nil {
		if _, err := assets.Open("billing/WalletAuth"); err == nil {
			t.Fatal("helper is publicly available")
		}
	}
}

func TestWalletAuthPrivatePipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file descriptors")
	}
	for i, tc := range []struct {
		script      string
		ok, timeout bool
	}{
		{"printf fixture >&3", true, false},
		{"printf fixture", false, false},
		{"printf fixture >&3; exit 1", false, false},
		{"printf 'a\\nb' >&3", false, false},
		{"printf '%0513d' 1 >&3", false, false},
		{"printf fixture >&3; exec /bin/sleep 10", false, true},
	} {
		path := filepath.Join(t.TempDir(), "test-reader")
		script := "#!/bin/sh\n[ \"$#\" -eq 0 ] && [ \"$(cat)\" = '测试卡' ] || exit 1\n" + tc.script + "\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		timeout := 5 * time.Second
		if tc.timeout {
			timeout = 250 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		got, err := walletAuthPipe(ctx, path, "测试卡")
		expired := errors.Is(ctx.Err(), context.DeadlineExceeded)
		cancel()
		if expired != tc.timeout || tc.ok != (err == nil) || tc.ok && string(got) != "fixture" || !tc.ok && (got != nil || strings.Contains(err.Error(), "fixture")) {
			t.Fatalf("unsafe output handling at case %d, expired=%t, rejected=%t", i, expired, err != nil)
		}
		clear(got)
	}
}

func TestSavedWalletAuthPrivatePipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file descriptors")
	}
	for i, tc := range []struct {
		script, alias, key string
		canceled           bool
	}{
		{"printf '备用\\nfixture' >&3", "备用", "fixture", false},
		{"printf '\\nfixture' >&3", "", "fixture", false},
		{"printf 'fixture' >&3", "", "", false},
		{"printf 'alias\\nfixture'", "", "", false},
		{"printf 'alias\\nfixture' >&3; exit 2", "", "", true},
		{"printf 'alias\\nfixture' >&3; exit 1", "", "", false},
		{"printf 'fixture\\nfixture' >&3", "", "", false},
		{"printf 'alias\\n' >&3", "", "", false},
		{"printf 'alias\\nfix\\nture' >&3", "", "", false},
		{"printf 'alias\\n%0513d' 1 >&3", "", "", false},
	} {
		path := filepath.Join(t.TempDir(), "test-reader")
		script := "#!/bin/sh\n[ \"$#\" -eq 0 ] && [ \"$(cat)\" = 'save:gemini' ] || exit 1\n" + tc.script + "\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		alias, key, err := savedWalletAuthPipe(t.Context(), path, "gemini")
		if alias != tc.alias || string(key) != tc.key || (err == nil) != (tc.key != "") || errors.Is(err, context.Canceled) != tc.canceled || err != nil && strings.Contains(err.Error(), "fixture") {
			t.Fatal("unsafe save result", i)
		}
		clear(key)
	}
}
