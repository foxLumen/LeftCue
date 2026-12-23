package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func BillingAvailable() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := fs.Stat(bundle, "dist/billing/Reader")
	return err == nil
}

var unavailable = errors.New("官网读取未完成")

// Run only the immutable WebKit reader embedded at build time. Its private
// bundle uses a stable application identifier across launches. The website
// data stays in WebKit, never in the HTTP service or the temporary directory.
func ReadBilling(ctx context.Context, source, mode string) ([]byte, error) {
	switch source {
	case "chatgpt", "play", "grok", "gemini", "deepseek", "bigmodel":
	default:
		return nil, unavailable
	}
	// Wallet setup stays in the user's browser. Even a pre-upgrade page
	// must never launch an embedded login for a new API balance.
	if mode == "connect" && (source == "deepseek" || source == "bigmodel" || source == "gemini") {
		return nil, unavailable
	}
	if mode == "refresh-play" && source != "gemini" {
		return nil, unavailable
	}
	if (mode != "refresh-play" && mode != "connect" && mode != "refresh" && mode != "clear") || !BillingAvailable() || ctx.Err() != nil {
		return nil, unavailable
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, unavailable
	}
	dir, err := os.MkdirTemp("", "leftcue-*.app")
	if err != nil {
		return nil, unavailable
	}
	defer os.RemoveAll(dir)
	base := filepath.Join(dir, "Contents")
	bin := filepath.Join(base, "MacOS", "Reader")
	if os.MkdirAll(filepath.Dir(bin), 0700) != nil {
		return nil, unavailable
	}
	for _, file := range []struct {
		path string
		perm os.FileMode
	}{
		{bin, 0700}, {filepath.Join(base, "Info.plist"), 0600},
	} {
		p, err := bundle.ReadFile("dist/billing/" + filepath.Base(file.path))
		if err != nil || os.WriteFile(file.path, p, file.perm) != nil {
			return nil, unavailable
		}
	}
	request, _ := json.Marshal(map[string]string{"source": source, "mode": mode})
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + os.TempDir(), "LANG=" + os.Getenv("LANG")}
	cmd.Stdin = bytes.NewReader(request)
	out, err := cmd.Output()
	if err != nil {
		return nil, unavailable
	}
	return result(out, mode)
}

func result(out []byte, mode string) ([]byte, error) {
	p := bytes.TrimSpace(out)
	if mode == "connect" && string(p) == `"login_timeout"` {
		return nil, errors.New("login_timeout")
	}
	if (mode == "refresh" || mode == "refresh-play") && string(p) == `"login_required"` {
		return nil, errors.New("login_required")
	}
	if len(p) < 2 || len(p) > 4096 || p[0] != '{' || !json.Valid(p) || (mode == "clear" && string(p) != "{}") {
		return nil, unavailable
	}
	return p, nil
}
