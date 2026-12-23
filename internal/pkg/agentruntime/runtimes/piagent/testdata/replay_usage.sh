#!/bin/sh
# 假的 pi --mode rpc:每条命令回成功,收到 prompt 后回放 $USAGE_FIXTURE。
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  command=$(printf '%s' "$line" | sed -n 's/.*"type":"\([a-z_]*\)".*/\1/p')
  case "$command" in
    get_state) data='{"sessionId":"pi-session"}' ;;
    get_entries) data='{"entries":[],"leafId":""}' ;;
    *) data='{}' ;;
  esac
  printf '{"id":"%s","type":"response","command":"%s","success":true,"data":%s}\n' "$id" "$command" "$data"
  if [ "$command" = prompt ]; then cat "$USAGE_FIXTURE"; fi
done
