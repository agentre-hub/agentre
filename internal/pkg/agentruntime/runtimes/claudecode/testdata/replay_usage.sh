#!/bin/sh
# 假的 claude CLI:每收到一条用户消息,就把 USAGE_FIXTURE 里实录的一轮输出原样放一遍。
while read -r _; do cat "$USAGE_FIXTURE"; done
