#!/usr/bin/env bash
# Wordy 本地开发服务一键管理脚本
#
#   ./dev.sh start    启动 API + 语音 worker + Web（占用端口的进程会先被杀掉）
#   ./dev.sh stop     关闭全部服务
#   ./dev.sh restart  关闭后重新启动
#   ./dev.sh status   查看各端口与进程状态
#
# 端口：API 8080、Web 5173、Go 语音 worker 8861
# 服务以独立会话后台运行，日志在 logs/，PID 记录在 logs/dev.pids
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT" || exit 1
export DEV_ROOT="$ROOT"

API_PORT=8080
WEB_PORT=5173
TTS_PORT=8861
PORTS=("$API_PORT" "$WEB_PORT" "$TTS_PORT")

LOG_DIR="$ROOT/logs"
API_LOG="$LOG_DIR/api.log"
WEB_LOG="$LOG_DIR/web.log"
PID_FILE="$LOG_DIR/dev.pids"
export DEV_PID_FILE="$PID_FILE"

mkdir -p "$LOG_DIR"

c_red() { printf '\033[31m%s\033[0m\n' "$*"; }
c_grn() { printf '\033[32m%s\033[0m\n' "$*"; }
c_ylw() { printf '\033[33m%s\033[0m\n' "$*"; }

# 监听指定端口的进程 PID 列表
port_pids() {
  lsof -nP -iTCP:"$1" -sTCP:LISTEN -t 2>/dev/null | sort -u
}

# 杀掉占用端口的进程：先 TERM，超时后 KILL
free_port() {
  local port="$1" pids pid i
  pids="$(port_pids "$port")"
  [ -z "$pids" ] && return 0

  c_ylw "端口 $port 已被占用，终止占用进程：$(echo "$pids" | tr '\n' ' ')"
  for pid in $pids; do
    [ "$pid" = "$$" ] && continue
    kill "$pid" 2>/dev/null
  done

  i=0
  while [ $i -lt 20 ]; do
    [ -z "$(port_pids "$port")" ] && return 0
    sleep 0.25
    i=$((i + 1))
  done

  for pid in $(port_pids "$port"); do
    [ "$pid" = "$$" ] && continue
    c_ylw "进程 $pid 未响应 TERM，强制结束"
    kill -9 "$pid" 2>/dev/null
  done
  sleep 0.5
}

# 等待端口开始监听
wait_port() {
  local port="$1" name="$2" i=0
  while [ $i -lt 120 ]; do
    if [ -n "$(port_pids "$port")" ]; then
      c_grn "  ✓ $name 已就绪 http://127.0.0.1:$port"
      return 0
    fi
    sleep 0.5
    i=$((i + 1))
  done
  c_red "  ✗ $name 启动超时（端口 $port 未监听），请查看日志"
  return 1
}

# 后台启动一个脱离当前终端会话的服务，并把 PID 记录到 PID_FILE
# 用法: spawn <logfile> <命令...>
spawn() {
  local logfile="$1"
  shift
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$logfile" "$@" <<'PY'
import os, sys
logfile, cmd = sys.argv[1], sys.argv[2:]
pid = os.fork()
if pid > 0:
    os._exit(0)
os.setsid()                      # 脱离终端会话，终端关闭后继续运行
pid = os.fork()
if pid > 0:
    os._exit(0)
os.chdir(os.environ.get("DEV_ROOT", "."))
fd = os.open(logfile, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o644)
os.dup2(fd, 1); os.dup2(fd, 2)
if fd > 2:
    os.close(fd)
with open(os.environ["DEV_PID_FILE"], "a") as f:
    f.write("%d group\n" % os.getpid())
os.execvp(cmd[0], cmd)
PY
  else
    nohup "$@" >>"$logfile" 2>&1 &
    disown 2>/dev/null
    echo "$! single" >> "$PID_FILE"
  fi
}

start_api() {
  free_port "$API_PORT"
  free_port "$TTS_PORT"
  c_grn "启动 API（go run ./cmd/api）..."
  spawn "$API_LOG" go run ./cmd/api
  wait_port "$API_PORT" "API" || return 1
  wait_port "$TTS_PORT" "语音 worker" || true
}

start_web() {
  free_port "$WEB_PORT"
  c_grn "启动 Web（npm run dev）..."
  spawn "$WEB_LOG" npm run dev
  wait_port "$WEB_PORT" "Web" || return 1
}

do_start() {
  : > "$PID_FILE"
  echo "== 检查端口占用 =="
  for port in "${PORTS[@]}"; do
    if [ -n "$(port_pids "$port")" ]; then
      free_port "$port"
    else
      c_grn "  · 端口 $port 空闲"
    fi
  done

  echo "== 启动服务 =="
  start_api || return 1
  start_web || return 1

  echo
  c_grn "全部启动完成："
  echo "  Web  http://localhost:$WEB_PORT"
  echo "  API  http://127.0.0.1:$API_PORT"
  echo "  日志 $API_LOG / $WEB_LOG"
}

do_stop() {
  echo "== 停止服务 =="
  if [ -f "$PID_FILE" ]; then
    while read -r pid mode; do
      [ -n "$pid" ] || continue
      if kill -0 "$pid" 2>/dev/null; then
        c_ylw "结束进程 $pid"
        if [ "$mode" = "group" ]; then
          kill -TERM -"$pid" 2>/dev/null   # 整个进程组，避免留下子进程
        fi
        kill -TERM "$pid" 2>/dev/null
      fi
    done < "$PID_FILE"
    rm -f "$PID_FILE"
  fi

  for port in "${PORTS[@]}"; do
    pids="$(port_pids "$port")"
    if [ -n "$pids" ]; then
      c_ylw "端口 $port 仍被占用，终止：$(echo "$pids" | tr '\n' ' ')"
      for pid in $pids; do
        [ "$pid" = "$$" ] && continue
        kill "$pid" 2>/dev/null
      done
      local i=0
      while [ $i -lt 20 ] && [ -n "$(port_pids "$port")" ]; do
        sleep 0.25
        i=$((i + 1))
      done
      for pid in $(port_pids "$port"); do
        [ "$pid" = "$$" ] && continue
        kill -9 "$pid" 2>/dev/null
      done
    fi
    c_grn "  ✓ 端口 $port 已释放"
  done
  c_grn "全部服务已停止。"
}

do_status() {
  for entry in "API:$API_PORT" "Web:$WEB_PORT" "语音 worker:$TTS_PORT"; do
    name="${entry%%:*}"
    port="${entry##*:}"
    pids="$(port_pids "$port")"
    if [ -n "$pids" ]; then
      c_grn "  ✓ $name  端口 $port  PID $(echo "$pids" | tr '\n' ' ')"
    else
      c_ylw "  ✗ $name  端口 $port  未运行"
    fi
  done
}

case "${1:-start}" in
  start)   do_start ;;
  stop)    do_stop ;;
  restart) do_stop; echo; do_start ;;
  status)  do_status ;;
  *)
    echo "用法: $0 {start|stop|restart|status}"
    exit 1
    ;;
esac
