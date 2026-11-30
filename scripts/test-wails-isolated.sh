#!/usr/bin/env bash
# wails 隔离运行的夹具测试：用假 wails 记录环境，验证临时目录、退出码、信号与并发。
set -euo pipefail

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
generator="$repo_root/scripts/wails-isolated.sh"
if [[ ! -f "$generator" ]]; then
  echo "missing generator: $generator" >&2
  exit 1
fi

tmp=$(mktemp -d)
tmp_area="$tmp/tmp area"
mkdir -p "$tmp_area"
tmp_area=$(CDPATH= cd -- "$tmp_area" && pwd -P)
pids=()
cleanup() {
  for pid in ${pids[@]+"${pids[@]}"}; do
    kill -KILL "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  rm -rf "$tmp"
}
trap cleanup EXIT

fake_dir="$tmp/fake wails dir"
mkdir -p "$fake_dir"
fake="$fake_dir/wails"
cat >"$fake" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
log="${FAKE_WAILS_LOG:?}"
mode=$(stat -c %a "$AGENTRE_KEYCHAIN_DIR" 2>/dev/null || stat -f %Lp "$AGENTRE_KEYCHAIN_DIR")
{
  printf 'args=%s\n' "$*"
  printf 'AGENTRE_DATA_DIR=%s\n' "${AGENTRE_DATA_DIR:-}"
  printf 'AGENTRE_KEYCHAIN_DIR=%s\n' "${AGENTRE_KEYCHAIN_DIR:-}"
  printf 'AGENTRE_ENV=%s\n' "${AGENTRE_ENV:-}"
  printf 'KEYCHAIN_MODE=%s\n' "$mode"
} >"$log"
mkdir -p "$AGENTRE_DATA_DIR/logs"
printf 'fake-data' >"$AGENTRE_DATA_DIR/marker"
printf 'fake-keychain' >"$AGENTRE_KEYCHAIN_DIR/marker"
if [[ -n "${FAKE_WAILS_PID_FILE:-}" ]]; then
  printf '%s\n' "$$" >"$FAKE_WAILS_PID_FILE"
fi
if [[ -n "${FAKE_WAILS_RELEASE:-}" ]]; then
  while [[ ! -e "$FAKE_WAILS_RELEASE" ]]; do
    sleep 0.05
  done
fi
if [[ "${FAKE_WAILS_HANG:-}" == 1 ]]; then
  # 真 wails 会再起一个 wailsbindings 子进程（应用本体）；这里的替身还不理会 TERM / INT / HUP。
  bash -c 'trap "" TERM INT HUP; printf "%s\n" "$$" >"$1"; while :; do sleep 0.2; done' _ "${FAKE_WAILS_PID_FILE}.app" &
  wait
fi
exit "${FAKE_WAILS_EXIT:-0}"
FAKE
chmod +x "$fake"

val() {
  sed -n "s/^$1=//p" "$2"
}

assert_no_leftovers() {
  local left
  left=$(find "$tmp_area" -mindepth 1 -maxdepth 1 -name 'agentre-wails.*' -print)
  if [[ -n "$left" ]]; then
    echo "leftover generate directories: $left" >&2
    exit 1
  fi
}

assert_under_temp_area() {
  case "$1" in
    "$tmp_area"/agentre-wails.*) ;;
    *)
      echo "generated dir is not under the run parent: $1" >&2
      exit 1
      ;;
  esac
}

# 成功：新数据目录 / 钥匙串目录 / AGENTRE_ENV=test，参数原样传给 wails。
success_log="$tmp/success.log"
FAKE_WAILS_LOG="$success_log" TMPDIR="$tmp_area" bash "$generator" "$fake" generate module
[[ "$(val args "$success_log")" == "generate module" ]]
[[ "$(val AGENTRE_ENV "$success_log")" == "test" ]]
success_data=$(val AGENTRE_DATA_DIR "$success_log")
success_keychain=$(val AGENTRE_KEYCHAIN_DIR "$success_log")
[[ -n "$success_data" && -n "$success_keychain" ]]
[[ "$success_data" != "$success_keychain" ]]
assert_under_temp_area "$success_data"
assert_under_temp_area "$success_keychain"
[[ "$(val KEYCHAIN_MODE "$success_log")" == "700" ]]
assert_no_leftovers

# 失败：保留 wails 的退出码，仍然清理本次目录。
failure_log="$tmp/failure.log"
set +e
FAKE_WAILS_EXIT=42 FAKE_WAILS_LOG="$failure_log" TMPDIR="$tmp_area" bash "$generator" "$fake" generate module
failure_status=$?
set -e
[[ "$failure_status" -eq 42 ]]
[[ -s "$failure_log" ]]
assert_no_leftovers

# 已导出的 AGENTRE_* 被覆盖，原目录里的标记文件不动。
exported_data="$tmp/exported data"
exported_keychain="$tmp/exported keychain"
mkdir -p "$exported_data" "$exported_keychain"
chmod 700 "$exported_keychain"
printf 'keep-data' >"$exported_data/marker"
printf 'keep-keychain' >"$exported_keychain/marker"
override_log="$tmp/override.log"
AGENTRE_DATA_DIR="$exported_data" AGENTRE_KEYCHAIN_DIR="$exported_keychain" AGENTRE_ENV=prod \
  FAKE_WAILS_LOG="$override_log" TMPDIR="$tmp_area" bash "$generator" "$fake" generate module
[[ "$(val AGENTRE_ENV "$override_log")" == "test" ]]
override_data=$(val AGENTRE_DATA_DIR "$override_log")
override_keychain=$(val AGENTRE_KEYCHAIN_DIR "$override_log")
[[ "$override_data" != "$exported_data" ]]
[[ "$override_keychain" != "$exported_keychain" ]]
assert_under_temp_area "$override_data"
assert_under_temp_area "$override_keychain"
[[ "$(cat "$exported_data/marker")" == "keep-data" ]]
[[ "$(cat "$exported_keychain/marker")" == "keep-keychain" ]]
assert_no_leftovers

# 中断：只向自己启动的 wrapper 发信号，wails 不能留下，退出码非零，目录清掉。
# 打开作业控制，让后台 wrapper 不继承“忽略 SIGINT”的非交互 shell 语义。
set -m
for signal in TERM INT HUP; do
  signal_log="$tmp/$signal.log"
  signal_pid="$tmp/$signal.pid"
  rm -f "$signal_pid" "$signal_pid.app"
  FAKE_WAILS_LOG="$signal_log" FAKE_WAILS_HANG=1 FAKE_WAILS_PID_FILE="$signal_pid" \
    TMPDIR="$tmp_area" bash "$generator" "$fake" generate module &
  wrapper_pid=$!
  pids+=("$wrapper_pid")
  for _ in $(seq 1 500); do
    [[ -s "$signal_pid" && -s "$signal_pid.app" ]] && break
    sleep 0.01
  done
  if [[ ! -s "$signal_pid" || ! -s "$signal_pid.app" ]]; then
    echo "fake wails did not start for $signal" >&2
    exit 1
  fi
  fake_pid=$(cat "$signal_pid")
  app_pid=$(cat "$signal_pid.app")
  pids+=("$app_pid")
  kill -s "$signal" "$wrapper_pid"
  set +e
  wait "$wrapper_pid"
  signal_status=$?
  set -e
  expected=143
  [[ "$signal" == "INT" ]] && expected=130
  [[ "$signal" == "HUP" ]] && expected=129
  if [[ "$signal_status" -ne "$expected" ]]; then
    echo "$signal exit status = $signal_status, want $expected" >&2
    exit 1
  fi
  if kill -0 "$fake_pid" 2>/dev/null; then
    echo "wails is still running after $signal: $fake_pid" >&2
    exit 1
  fi
  if kill -0 "$app_pid" 2>/dev/null; then
    echo "the app started by wails is still running after $signal: $app_pid" >&2
    exit 1
  fi
  assert_no_leftovers
  pids=()
done
set +m

# 并发：两次运行各自一个目录，互不覆盖。
release="$tmp/release"
parallel_log_1="$tmp/parallel-1.log"
parallel_log_2="$tmp/parallel-2.log"
FAKE_WAILS_RELEASE="$release" FAKE_WAILS_LOG="$parallel_log_1" TMPDIR="$tmp_area" bash "$generator" "$fake" generate module &
parallel_1=$!
pids+=("$parallel_1")
FAKE_WAILS_RELEASE="$release" FAKE_WAILS_LOG="$parallel_log_2" TMPDIR="$tmp_area" bash "$generator" "$fake" generate module &
parallel_2=$!
pids+=("$parallel_2")
for _ in $(seq 1 500); do
  [[ -s "$parallel_log_1" && -s "$parallel_log_2" ]] && break
  sleep 0.01
done
if [[ ! -s "$parallel_log_1" || ! -s "$parallel_log_2" ]]; then
  echo "parallel generate runs did not both start" >&2
  exit 1
fi
parallel_data_1=$(val AGENTRE_DATA_DIR "$parallel_log_1")
parallel_data_2=$(val AGENTRE_DATA_DIR "$parallel_log_2")
[[ -n "$parallel_data_1" && -n "$parallel_data_2" ]]
[[ "$parallel_data_1" != "$parallel_data_2" ]]
[[ -d "$parallel_data_1" && -d "$parallel_data_2" ]]
touch "$release"
wait "$parallel_1"
wait "$parallel_2"
pids=()
assert_no_leftovers

# build 也会启动应用生成绑定：参数（含空格）原样传给 wails，同样用一次性目录。
build_log="$tmp/build.log"
FAKE_WAILS_LOG="$build_log" TMPDIR="$tmp_area" bash "$generator" "$fake" build -ldflags="-s -w"
[[ "$(val args "$build_log")" == "build -ldflags=-s -w" ]]
[[ "$(val AGENTRE_ENV "$build_log")" == "test" ]]
assert_under_temp_area "$(val AGENTRE_DATA_DIR "$build_log")"
build_dry_run=$(make -n -C "$repo_root" build WAILS="$fake")
grep -F "scripts/wails-isolated.sh \"$fake\" build" <<<"$build_dry_run" >/dev/null || {
  echo "make build does not use wails-isolated.sh" >&2
  exit 1
}

# Makefile 集成：generate 必须走这个脚本，路径里的空格要能传过去。
dry_run=$(make -n -C "$repo_root" generate WAILS="$fake")
grep -F 'scripts/wails-isolated.sh' <<<"$dry_run" >/dev/null
grep -F "$fake" <<<"$dry_run" >/dev/null
make_log="$tmp/make.log"
FAKE_WAILS_LOG="$make_log" TMPDIR="$tmp_area" make -C "$repo_root" generate WAILS="$fake" >/dev/null
[[ "$(val args "$make_log")" == "generate module" ]]
[[ "$(val AGENTRE_ENV "$make_log")" == "test" ]]
assert_under_temp_area "$(val AGENTRE_DATA_DIR "$make_log")"
assert_no_leftovers

echo "wails-isolated fixture tests passed"
