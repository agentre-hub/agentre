#!/bin/sh
# 假的 claude CLI:USAGE_FIXTURE 里实录了好几轮。每收到一条用户消息,就按 USAGE_TURNS(空格
# 分隔,每条消息对应几条收尾帧)接着往下放;放完从头再来。
set -f
# shellcheck disable=SC2086
set -- $USAGE_TURNS
total=0
for n in "$@"; do total=$((total + n)); done
from=0
while read -r _; do
  awk -v from="$from" -v to="$((from + $1))" '
    BEGIN { done = 0 }
    done >= from && done < to { print }
    /^{"type":"result"/ { done++ }' "$USAGE_FIXTURE"
  from=$(((from + $1) % total))
  first=$1
  shift
  set -- "$@" "$first"
done
