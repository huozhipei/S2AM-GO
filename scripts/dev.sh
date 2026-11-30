#!/usr/bin/env bash
# Compatible with macOS Bash 3.2 and Linux Bash.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

log() { printf '[dev] %s\n' "$*"; }
fail() { log "错误：$*" >&2; exit 1; }

case "${1:-}" in
  -h|--help)
    printf '%s\n' \
      '用法：bash scripts/dev.sh' \
      '加载项目根目录 .env，安装依赖、构建并启动后端和前端热更新。' \
      '日志直接输出到控制台；Ctrl+C 同时停止两个服务。' \
      '后端监听地址由 S2AM_LISTEN_ADDR 指定（默认 127.0.0.1:33777），前端使用 5173 端口。' \
      '默认持续等待首次迁移完成；可用 S2AM_DEV_STARTUP_TIMEOUT 设置等待秒数。' \
      '注意：S2AM_AUTO_MIGRATE=true 时，后端启动会修改配置的数据库。'
    exit 0
    ;;
  '') ;;
  *) fail "不支持的参数：$1（使用 --help 查看用法）" ;;
esac
[[ $# -le 1 ]] || fail '参数过多'

for tool in go node npm curl; do
  command -v "$tool" >/dev/null 2>&1 || fail "缺少依赖：$tool"
done
[[ -f .env ]] || fail '缺少 .env，请复制 .env.example 为 .env 并填写数据库连接和主密钥。'
# .env is a trusted local shell file. Never print its contents or enable xtrace.
set -a
source ./.env
set +a
[[ -n "${S2AM_DATABASE_URL:-}" ]] || fail '请在 .env 中配置 S2AM_DATABASE_URL'
[[ -n "${S2AM_MASTER_KEY:-}" ]] || fail '请在 .env 中配置 S2AM_MASTER_KEY'
export S2AM_LISTEN_ADDR="${S2AM_LISTEN_ADDR:-127.0.0.1:33777}"
backend_url="$(node --input-type=commonjs <<'JS'
const address = process.env.S2AM_LISTEN_ADDR.replace(/^(?=:)|^0\.0\.0\.0(?=:)|^\[::\](?=:)/, '127.0.0.1');
try {
  console.log(new URL(`http://${address}`).origin);
} catch {
  console.error('[dev] 错误：S2AM_LISTEN_ADDR 必须是有效的 host:port 监听地址。');
  process.exit(1);
}
JS
)"

startup_timeout="${S2AM_DEV_STARTUP_TIMEOUT:-0}"
[[ "$startup_timeout" =~ ^(0|[1-9][0-9]{0,5})$ ]] || fail 'S2AM_DEV_STARTUP_TIMEOUT 必须是 0～999999 的整数秒数（0 表示不限时）。'

# Fail before building or starting the scheduler; never kill existing services.
node --input-type=commonjs - "$backend_url" <<'JS'
const net = require('node:net');
(async () => {
  const backend = new URL(process.argv[2]);
  for (const [host, port] of [[backend.hostname.replace(/^\[|\]$/g, ''), Number(backend.port || 80)], ['127.0.0.1', 5173]]) {
    await new Promise((resolve, reject) => {
      const server = net.createServer();
      server.once('error', () => reject(new Error(`端口 ${port} 不可用，请先停止占用该端口的服务。`)));
      server.listen(port, host, () => server.close(resolve));
    });
  }
})().catch(error => { console.error(`[dev] ${error.message}`); process.exitCode = 1; });
JS

log '安装前端锁定依赖…'
npm --prefix web ci
log '构建嵌入式前端资源…'
npm --prefix web run build
log '编译本地 Go 后端…'
mkdir -p bin
go build -o bin/s2am-go-dev ./cmd/s2am-go

backend_pid=''
frontend_pid=''
cleanup() {
  local status=$? pid remaining=0
  trap - EXIT
  trap '' INT TERM
  log '停止本次启动的开发服务…'
  for pid in "$frontend_pid" "$backend_pid"; do
    [[ -z "$pid" ]] || kill -TERM "$pid" 2>/dev/null || true
  done
  # The backend allows 15 seconds for graceful shutdown.
  while [[ $remaining -lt 20 ]]; do
    local alive=0
    for pid in "$frontend_pid" "$backend_pid"; do
      if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then alive=1; fi
    done
    [[ $alive -eq 1 ]] || break
    sleep 1
    remaining=$((remaining + 1))
  done
  for pid in "$frontend_pid" "$backend_pid"; do
    if [[ -n "$pid" ]]; then
      kill -KILL "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

check_process() {
  local pid=$1 name=$2 status=0
  if ! kill -0 "$pid" 2>/dev/null; then
    wait "$pid" || status=$?
    log "${name} 已退出（退出码 ${status}），请检查上方日志。" >&2
    [[ $status -ne 0 ]] || status=1
    exit "$status"
  fi
}

log '启动后端；自动迁移行为由 .env 中的 S2AM_AUTO_MIGRATE 控制。'
./bin/s2am-go-dev &
backend_pid=$!
log "等待后端就绪；首次数据库迁移可能较慢（超时设置：${startup_timeout} 秒，0 表示不限时）。"
startup_started=$SECONDS
next_progress=10
while true; do
  check_process "$backend_pid" '后端'
  if curl --noproxy '*' --fail --silent --output /dev/null --max-time 1 "${backend_url}/readyz"; then
    break
  fi
  elapsed=$((SECONDS - startup_started))
  if [[ "$startup_timeout" -gt 0 && "$elapsed" -ge "$startup_timeout" ]]; then
    fail "后端等待已达到 ${startup_timeout} 秒，将停止服务；若正在迁移，可增大 S2AM_DEV_STARTUP_TIMEOUT 或设为 0。"
  fi
  if [[ "$elapsed" -ge "$next_progress" ]]; then
    log "已等待 ${elapsed} 秒，后端仍在启动；可能正在迁移或等待数据库锁。可按 Ctrl+C 停止。"
    next_progress=$((elapsed + 10))
  fi
  sleep 1
done
check_process "$backend_pid" '后端'

log '启动前端热更新…'
# Run Vite directly so that the tracked PID is the server, not an npm wrapper.
node web/node_modules/vite/bin/vite.js --config web/vite.config.ts web --host 127.0.0.1 --strictPort --clearScreen false &
frontend_pid=$!
log "前端：http://127.0.0.1:5173/ | 后端：${backend_url}/"
log '日志实时输出到当前控制台。按 Ctrl+C 停止全部开发服务；Go 代码修改后需重新运行此脚本。'
while true; do
  check_process "$backend_pid" '后端'
  check_process "$frontend_pid" '前端'
  sleep 1
done
