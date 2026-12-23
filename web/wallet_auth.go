package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const walletHelper = "dist/billing/WalletAuth"

var errWalletAuth = errors.New("未完成余额授权")

func WalletAuthAvailable() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	info, err := fs.Stat(bundle, walletHelper)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// Keep the entire label visible. Reject ambiguous labels instead of
// truncating different account names to the same confirmation text.
func validWalletAlias(alias string) bool {
	return strings.TrimSpace(alias) != "" && utf8.ValidString(alias) && utf8.RuneCountInString(alias) <= 64 &&
		strings.IndexFunc(alias, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// PromptDeepSeek opens a one-shot local dialog. Only the caller receives
// the result and must clear it on disconnect or rejection.
func PromptDeepSeek(ctx context.Context, alias string) ([]byte, error) {
	return promptWallet(ctx, "deepseek", alias)
}
func PromptBigModel(ctx context.Context, alias string) ([]byte, error) {
	return promptWallet(ctx, "bigmodel", alias)
}
func promptWallet(ctx context.Context, source, alias string) ([]byte, error) {
	if (source != "deepseek" && source != "bigmodel") || ctx.Err() != nil || !validWalletAlias(alias) || !WalletAuthAvailable() {
		return nil, errWalletAuth
	}
	bin, cleanup, err := walletAuthBinary()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return walletAuthPipe(ctx, bin, source+"\n"+alias)
}

// PromptWalletKey is for saving a separate entry, never for authorizing
// a payment or a balance request. The caller must clear the returned key.
func PromptWalletKey(ctx context.Context, source string) (string, []byte, error) {
	if (source != "deepseek" && source != "bigmodel" && source != "gemini") || ctx.Err() != nil || !WalletAuthAvailable() {
		return "", nil, errWalletAuth
	}
	bin, cleanup, err := walletAuthBinary()
	if err != nil {
		return "", nil, err
	}
	defer cleanup()
	return savedWalletAuthPipe(ctx, bin, source)
}

func walletAuthBinary() (string, func(), error) {
	helper, err := bundle.ReadFile(walletHelper)
	if err != nil {
		return "", nil, errWalletAuth
	}
	dir, err := os.MkdirTemp("", "leftcue-auth-*")
	if err != nil {
		return "", nil, errWalletAuth
	}
	cleanup := func() { os.RemoveAll(dir) }
	bin := filepath.Join(dir, "WalletAuth")
	if os.WriteFile(bin, helper, 0700) != nil {
		cleanup()
		return "", nil, errWalletAuth
	}
	return bin, cleanup, nil
}

func validWalletKeyBytes(key []byte) bool {
	if len(key) == 0 || len(key) > 512 {
		return false
	}
	for _, b := range key {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func walletAuthPipe(ctx context.Context, bin, request string) ([]byte, error) {
	key, err := walletPipeBytes(ctx, bin, request, 512)
	if err != nil {
		return nil, err
	}
	if !validWalletKeyBytes(key) {
		clear(key)
		return nil, errWalletAuth
	}
	return key, nil
}

func savedWalletAuthPipe(ctx context.Context, bin, source string) (string, []byte, error) {
	// A distinct mode prevents a save-only prompt from being accepted as
	// authorization. The optional label is at most 64 UTF-8 scalars.
	raw, err := walletPipeBytes(ctx, bin, "save:"+source, 64*utf8.UTFMax+1+512)
	if err != nil {
		return "", nil, err
	}
	alias, key, ok := bytes.Cut(raw, []byte("\n"))
	if !ok || !validWalletKeyBytes(key) || (len(alias) > 0 && !validWalletAlias(string(alias))) || bytes.Contains(alias, key) {
		clear(raw)
		return "", nil, errWalletAuth
	}
	return string(alias), key, nil
}

// fd 3 is an anonymous pipe. Neither standard stream, argv nor the
// environment carries the authorization. No process output is logged.
func walletPipeBytes(ctx context.Context, bin, request string, limit int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, errWalletAuth
	}
	defer reader.Close()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = filepath.Dir(bin)
	cmd.Env = []string{"HOME=" + cmd.Dir, "TMPDIR=" + cmd.Dir, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	cmd.Stdin = strings.NewReader(request)
	cmd.ExtraFiles = []*os.File{writer}
	err = cmd.Run()
	writer.Close()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 && ctx.Err() == nil {
		return nil, context.Canceled
	}
	if err != nil || ctx.Err() != nil {
		return nil, errWalletAuth
	}
	// The helper writes under 1 KiB, well below the pipe capacity.
	if reader.SetReadDeadline(time.Now().Add(time.Second)) != nil {
		return nil, errWalletAuth
	}
	key := make([]byte, limit+1)
	n, err := io.ReadFull(reader, key)
	if err != io.ErrUnexpectedEOF || n == 0 || ctx.Err() != nil {
		clear(key)
		return nil, errWalletAuth
	}
	return key[:n:n], nil
}
