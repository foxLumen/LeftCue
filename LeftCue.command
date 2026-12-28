#!/bin/sh
# Temporary job for the current macOS login. No login item or LaunchAgent file.
set -eu
cd "$(dirname "$0")"
bin="$PWD/bin/leftcue"
label=local.leftcue.dashboard
url=http://127.0.0.1:18426
ready() {
  /usr/bin/curl --noproxy '*' --max-time 2 -fsS "$url/api/status" 2>/dev/null | /usr/bin/grep -q '"running":'
}
case "${1:-open}" in
  stop)
    if /bin/launchctl list "$label" >/dev/null 2>&1; then
      /bin/launchctl remove "$label"
      # remove returns before launchd releases the label for another submit.
      retries=60
      while /bin/launchctl list "$label" >/dev/null 2>&1; do
        if [ "$retries" -eq 0 ]; then
          echo "等待 LeftCue 后台服务卸载超时，请稍后再启动。" >&2
          exit 1
        fi
        sleep 0.25
        retries=$((retries - 1))
      done
      echo "已停止本次登录的 LeftCue 后台服务。"
    else
      echo "本次登录没有由此脚本启动的 LeftCue 服务。"
    fi
    exit 0 ;;
  status)
    if ready; then echo "LeftCue 正在运行 $url/"; else echo "LeftCue 未运行"; exit 1; fi
    exit 0 ;;
  start|open) ;;
  *) echo "用法 $0 [start|stop|status|open]" >&2; exit 2 ;;
esac
if ! ready; then
  if [ ! -x "$bin" ]; then
    echo "未找到 bin/leftcue，请在项目根目录执行 make build。" >&2
    exit 1
  fi
  if ! /bin/launchctl list "$label" >/dev/null 2>&1; then
    # launchd can stall in dyld before main when reopening a freshly built
    # binary under Documents. Stage this build atomically in the app's own
    # directory. The database and all input paths stay where they are.
    support="$HOME/Library/Application Support/LeftCue"
    runtime="$support/runtime"
    exe="$runtime/leftcue"
    if [ -L "$support" ] || [ -L "$runtime" ] || [ -L "$exe" ]; then
      echo "无法使用符号链接作为 LeftCue 运行目录。" >&2
      exit 1
    fi
    (umask 077; /bin/mkdir -p "$runtime")
    /usr/bin/install -C -m 700 "$bin" "$exe"
    # Keep the optional project archive out of background discovery. The
    # dashboard continues watching its own imports/grok directory.
    archive="$PWD/data/local/grok/original"
    if [ -d "$archive" ] && [ ! -L "$archive" ]; then
      "$bin" -import-grok-archive "$archive" || echo "旧归档未完全同步，继续启动本机服务。" >&2
    fi
    /bin/launchctl submit -l "$label" -- "$exe" -account-sync -price-sync
  fi
  # On first use after a rebuild, launchd may have a PID for several
  # seconds before the executable reaches its HTTP listener.
  deadline=$(( $(date +%s) + 30 ))
  until ready; do
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "等待 LeftCue 响应超时，请检查 18426 端口或运行 ./LeftCue.command status 查看状态。" >&2
      exit 1
    fi
    sleep 0.25
  done
fi
echo "LeftCue 正在运行 $url/"
if [ "${1:-open}" = open ]; then /usr/bin/open "$url/"; fi
