#!/bin/sh
# 假的 codex app-server:应答握手与开线程,每次 turn/start 之后回放 $USAGE_FIXTURE。
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/^{"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"id":%s,"result":{}}\n' "$id" ;;
    *'"method":"thread/start"'*) printf '{"id":%s,"result":{"thread":{"id":"thread-main"},"model":"gpt-6.2-sol"}}\n' "$id" ;;
    *'"method":"turn/start"'*) printf '{"id":%s,"result":{"turn":{"id":"turn-1"}}}\n' "$id"; cat "$USAGE_FIXTURE" ;;
  esac
done
