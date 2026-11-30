#!/usr/bin/env bash
# 用一次性的数据目录、钥匙串目录和 AGENTRE_ENV=test 运行 wails（generate module / build）。
# 这两条命令会把应用编译成 wailsbindings 再真的启动一次来生成绑定；不隔离就会打开开发者
# 自己的数据库与钥匙串，还会改写 home 里的技能。wails dev 是真的在用应用，不走这里。
# 成功、失败或中断时，先停掉 wails 和它启动的进程，再只删除本次 mktemp 创建的目录。
set -u

if [[ $# -lt 2 || -z "$1" ]]; then
  echo "usage: $0 <wails> <args...>" >&2
  exit 2
fi
wails=$1
shift

tmp_parent=$(CDPATH= cd -- "${TMPDIR:-/tmp}" 2>/dev/null && pwd -P) || {
  echo "wails-isolated: TMPDIR is not accessible: ${TMPDIR:-/tmp}" >&2
  exit 1
}
run_root=
child_pid=

# process_tree 打印 $1 和它的全部子孙进程的 PID。没有可用的 ps 时只打印 $1。
process_tree() {
  echo "$1"
  ps -A -o pid= -o ppid= 2>/dev/null | awk -v root="$1" '
    { parent[$1] = $2 }
    END {
      for (pid in parent) {
        for (p = parent[pid]; p > 1; p = parent[p]) {
          if (p == root) { print pid; break }
        }
      }
    }'
}

# stop_child 先 TERM 整棵进程树，最多等 5 秒，再 KILL 剩下的：应用还在写的时候不能删它的目录。
stop_child() {
  local pids pid alive
  pids=$(process_tree "$child_pid")
  for pid in $pids; do kill "$pid" 2>/dev/null || true; done
  for _ in $(seq 1 50); do
    alive=
    for pid in $pids; do
      if [[ "$pid" != "$child_pid" ]] && kill -0 "$pid" 2>/dev/null; then alive="$alive $pid"; fi
    done
    if [[ -z "$alive" ]] && ! kill -0 "$child_pid" 2>/dev/null; then break; fi
    sleep 0.1
  done
  for pid in $pids; do kill -KILL "$pid" 2>/dev/null || true; done
  wait "$child_pid" 2>/dev/null || true
  for _ in $(seq 1 20); do
    alive=
    for pid in $pids; do kill -0 "$pid" 2>/dev/null && alive=1; done
    [[ -z "$alive" ]] && break
    sleep 0.05
  done
  child_pid=
}

cleanup() {
  [[ -n "$child_pid" ]] && stop_child
  if [[ -n "$run_root" && -d "$run_root" ]]; then
    case "$run_root" in
      "$tmp_parent"/agentre-wails.*) rm -rf -- "$run_root" ;;
      *) echo "wails-isolated: refusing to remove unexpected path: $run_root" >&2 ;;
    esac
  fi
}

on_signal() {
  # 清理期间忽略后续信号，免得清到一半被打断。
  trap - EXIT
  trap '' INT TERM HUP
  cleanup
  exit "$1"
}

trap cleanup EXIT
trap 'on_signal 130' INT
trap 'on_signal 143' TERM
trap 'on_signal 129' HUP

run_root=$(mktemp -d "$tmp_parent/agentre-wails.XXXXXX") || exit 1
data_dir="$run_root/data"
keychain_dir="$run_root/keychain"
mkdir -p "$data_dir" || exit 1
mkdir -m 700 "$keychain_dir" || exit 1

# 显式 export 覆盖调用方已导出的同名变量，只影响本次 wails 子进程。
export AGENTRE_DATA_DIR="$data_dir"
export AGENTRE_KEYCHAIN_DIR="$keychain_dir"
export AGENTRE_ENV=test

"$wails" "$@" &
child_pid=$!
wait "$child_pid"
status=$?
child_pid=
exit "$status"
