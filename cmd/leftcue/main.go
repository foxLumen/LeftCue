package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"leftcue/internal/collect"
	"leftcue/internal/keychain"
	"leftcue/internal/local"
	"leftcue/web"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--agy-forward" {
		// An opt-in statusLine consumer. No terminal output, database, or agents.
		// An incomplete pipe must never stall the user's status line.
		defer time.AfterFunc(time.Second, func() { os.Exit(0) }).Stop()
		if dir, err := os.UserConfigDir(); err == nil {
			local.ForwardAgyStatus(filepath.Join(dir, "LeftCue"), os.Stdin)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--agy-status" {
		// This child receives only the CLI status-line JSON on stdin.
		// Do not initialize the dashboard, take locks or emit diagnostics.
		if len(os.Args) == 4 {
			collect.AgyStatusLine(os.Stdin, os.Args[2], os.Args[3])
		}
		return
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// Set only for the container image at link time. Native builds always listen
// on loopback. Docker forwards its host loopback port over a bridge, while
// the HTTP Host and Origin checks still require the exact local browser URL.
var containerImage string

func listenDashboard(port int, container bool) (net.Listener, string, error) {
	ip := "127.0.0.1"
	if container {
		ip = "0.0.0.0"
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return nil, "", err
	}
	return ln, net.JoinHostPort("127.0.0.1", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)), nil
}

func run() error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	port := flag.Int("port", 18426, "仅监听 127.0.0.1 的端口")
	dir := flag.String("data-dir", filepath.Join(config, "LeftCue"), "LeftCue 专用数据目录")
	noScan := flag.Bool("no-scan", false, "仅查看缓存，不读取 Agent 文件")
	prices := flag.Bool("price-sync", false, "每天从公开价表和欧洲央行读取模型价格和汇率")
	accounts := flag.Bool("account-sync", false, "按页面与 Agent 活动只读核对本机账号和已连接的官网")
	grokDir := flag.String("grok-dir", "", "可选的 Grok 官网原始 CSV 归档目录")
	archive := flag.String("import-grok-archive", "", "只增量导入指定目录的 Grok CSV 后退出")
	confirmGemini := flag.Bool("confirm-gemini-api", false, "仅将已核实的 Gemini CLI 用量标识逐笔登记为 Gemini API 后退出")
	var moveBefore int64
	allowRename := flag.Bool("allow-directory-rename", false, "与 -directory-move-before 一起使用，确认搬迁时目录改名")
	flag.Func("directory-move-before", "合并同名目录搬迁前的用量，参数为本地日期 YYYY-MM-DD 旧路径 新路径", func(value string) error {
		before, err := time.ParseInLocation(time.DateOnly, value, time.Local)
		if err != nil || before.Unix() <= 0 {
			return errors.New("请使用有效日期 YYYY-MM-DD")
		}
		moveBefore = before.Unix()
		return nil
	})
	flag.Parse()
	if *confirmGemini {
		if flag.NArg() == 0 || *archive != "" || *accounts || *noScan || *grokDir != "" || moveBefore != 0 || *allowRename {
			return errors.New("请单独使用 -confirm-gemini-api 和已核实的用量记录标识")
		}
		store, err := local.Open(*dir)
		if err != nil {
			return errors.New("不能打开 LeftCue 数据目录")
		}
		defer store.Close()
		return store.ConfirmGeminiAPI(context.Background(), flag.Args())
	}
	if *allowRename && moveBefore == 0 {
		return errors.New("请同时指定 -directory-move-before 和两个目录")
	}
	if moveBefore != 0 {
		if flag.NArg() != 2 || *archive != "" || *accounts || *noScan || *grokDir != "" {
			return errors.New("请单独使用 -directory-move-before YYYY-MM-DD 旧路径 新路径")
		}
		store, err := local.Open(*dir)
		if err != nil {
			return errors.New("不能打开 LeftCue 数据目录")
		}
		defer store.Close()
		if *allowRename {
			return store.RecordDirectoryRename(context.Background(), flag.Arg(0), flag.Arg(1), moveBefore)
		}
		return store.RecordDirectoryMove(context.Background(), flag.Arg(0), flag.Arg(1), moveBefore)
	}
	if *archive != "" {
		if *noScan || *accounts || *grokDir != "" {
			return errors.New("请单独使用归档导入模式")
		}
		store, err := local.Open(*dir)
		if err != nil {
			return errors.New("不能打开 LeftCue 数据目录")
		}
		defer store.Close()
		updated, err := store.ImportGrokArchive(context.Background(), *archive)
		if updated > 0 {
			log.Printf("已更新 %d 份 Grok 归档", updated)
		}
		return err
	}
	if *port < 0 || *port > 65535 {
		return errors.New("端口无效")
	}
	assets, err := web.Assets()
	if err != nil {
		return errors.New("缺少网页资源，请先运行 make build")
	}
	ln, host, err := listenDashboard(*port, containerImage == "yes")
	if err != nil {
		return fmt.Errorf("监听失败，请检查是否已启动 LeftCue 或指定 -port: %w", err)
	}
	defer ln.Close()
	if runtime.GOMAXPROCS(0) > 2 {
		runtime.GOMAXPROCS(2)
	}
	debug.SetMemoryLimit(192 << 20)
	store, err := local.Open(*dir)
	if err != nil {
		return fmt.Errorf("不能打开 LeftCue 数据目录: %w", err)
	}
	defer store.Close()
	if *noScan {
		store.UseCacheOnly()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *prices && !*noScan {
		done := make(chan struct{})
		go func() { defer close(done); store.RunPriceSync(ctx) }()
		defer func() { cancel(); <-done }()
	}
	var syncer *local.QuotaSync
	if *accounts && !*noScan {
		syncer, err = local.NewQuotaSync(ctx, store, accountReaders(home))
		if err != nil {
			return errors.New("无法读取账号同步计划")
		}
		if web.BillingAvailable() {
			syncer.SetBrowserReader(web.ReadBilling)
		}
		if web.WalletAuthAvailable() {
			syncer.SetDeepSeekReader(web.PromptDeepSeek, local.ReadDeepSeekBalance)
			syncer.SetBigModelReader(web.PromptBigModel, local.ReadBigModelBalance)
			syncer.UseWalletFiles(home)
			syncer.UseDeepSeekKeychain(keychain.DeepSeek())
			syncer.UseBigModelKeychain(keychain.BigModel())
			syncer.UseWalletKeyStore(web.PromptWalletKey, keychain.Gemini())
		}
		if stop, listenErr := local.ListenAgyStatus(ctx, *dir, syncer.ApplyAgyStatus); listenErr == nil {
			defer stop()
		} else if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
			log.Print("无法接收 Antigravity 状态栏，仍可按需读取")
		}
		syncer.WatchActivity()
		defer func() { cancel(); syncer.Wait() }()
	}
	discover := func() []collect.Source {
		store.SetCatalog(collect.Catalog(home))
		store.SetChatGPTDirectoryNames(collect.ChatGPTDirectoryNames(home))
		if err := store.SetOrcaWorktrees(ctx, collect.OrcaWorktrees(home)); err != nil && ctx.Err() == nil {
			log.Print("未能更新 Orca 工作树归属，保留上次记录")
		}
		return collect.Discover(home, *dir, *grokDir)
	}
	refresh := func() bool { return ctx.Err() == nil && store.Refresh(ctx, discover) }
	server := &http.Server{Handler: store.Handler(host, assets, refresh, syncer), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	log.Printf("LeftCue http://%s/  本机访问", host)
	tick := time.NewTimer(store.RefreshIfDue(ctx, discover))
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			tick.Reset(store.RefreshIfDue(ctx, discover))
		case <-ctx.Done():
			timeout, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			return server.Shutdown(timeout)
		case err := <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		}
	}
}

// launchd's PATH omits Homebrew. Only use known installation directories,
// never a project executable or a command supplied by a browser request.
func accountReaders(home string) []local.QuotaReader {
	var readers []local.QuotaReader
	if collect.CursorAccountAvailable(home) {
		cursor := local.QuotaReader{Source: "cursor", ReadAll: func(ctx context.Context) ([]collect.Quota, error) {
			values, err := collect.CursorAccount(ctx, home)
			for i := range values {
				values[i].Source = "cursor"
			}
			return values, err
		}, CursorWeekly: func(ctx context.Context, account collect.Quota) (collect.Limit, error) {
			return collect.CursorWeeklyUsage(ctx, home, account)
		}}
		if collect.CursorCanAuthorize {
			cursor.CursorAuthorize = func(ctx context.Context, account collect.Quota) (collect.Limit, error) {
				return collect.AuthorizeCursorWeekly(ctx, home, account)
			}
		}
		readers = append(readers, cursor)
	}
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	if fi, err := os.Lstat(filepath.Join(dir, "auth.json")); filepath.IsAbs(dir) && err == nil && fi.Mode().IsRegular() {
		readers = append(readers, local.QuotaReader{Source: "codex", Read: func(ctx context.Context) (collect.Quota, error) { return collect.CodexQuota(ctx, dir) }})
	}
	for _, bin := range []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".gemini", "bin")} {
		command := filepath.Join(bin, "agy")
		if info, err := os.Stat(command); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		query := func(ctx context.Context, email string) (collect.Quota, error) {
			q, err := collect.AntigravityQuotaFor(ctx, command, email)
			if err == nil {
				collect.SupplementAntigravity(ctx, home, &q)
			}
			return q, err
		}
		readers = append(readers, local.QuotaReader{Source: "agy", ManualOnly: true, ReadGoogle: query, Read: func(ctx context.Context) (collect.Quota, error) { return query(ctx, "") }})
		break
	}
	return readers
}
