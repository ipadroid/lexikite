#!/bin/bash
# 检查 Wordy 公网 IP 证书有效期，临近过期或已过期时通过飞书机器人告警。
# 模板默认 203.0.113.10 为文档保留 IP 占位，部署时通过 CERT_ALERT_SNI/CERT_ALERT_CERT 或改默认值填真实值。
# 用法：cert-alert.sh          常规检查（剩余天数 < WARN_DAYS 才发送）
#       cert-alert.sh --test   强制发送一条测试消息
set -uo pipefail

CONFIG="${CERT_ALERT_CONFIG:-/etc/wordy/cert-alert.env}"
CERT_FILE="${CERT_ALERT_CERT:-/var/lib/wordy-acme/certificates/203.0.113.10.crt}"
ENDPOINT="${CERT_ALERT_ENDPOINT:-127.0.0.1:443}"
SNI="${CERT_ALERT_SNI:-203.0.113.10}"
SITE="https://${SNI}/"
WARN_DAYS="${CERT_ALERT_WARN_DAYS:-3}"

if [ ! -r "$CONFIG" ]; then
  echo "cert-alert: cannot read $CONFIG" >&2
  exit 1
fi
# shellcheck disable=SC1090
. "$CONFIG"

log() { echo "cert-alert: $*"; }

# 优先看线上实际服务的证书，失败再回落到本地证书文件。
live_enddate="$(echo | openssl s_client -connect "$ENDPOINT" -servername "$SNI" 2>/dev/null \
  | openssl x509 -noout -enddate 2>/dev/null | cut -d= -f2-)"
source_desc="线上 $ENDPOINT"
if [ -z "$live_enddate" ]; then
  live_enddate="$(openssl x509 -noout -enddate -in "$CERT_FILE" 2>/dev/null | cut -d= -f2-)"
  source_desc="本地 $CERT_FILE"
fi

send_feishu() {
  local text="$1" ts sign payload resp
  ts=$(date +%s)
  sign=""
  if [ -n "${FEISHU_SECRET:-}" ]; then
    # 飞书加签：以 "timestamp\nsecret" 作为 HMAC-SHA256 的 key，消息为空。
    local string_to_sign
    string_to_sign=$(printf '%s\n%s' "$ts" "$FEISHU_SECRET")
    sign=$(printf '%s' "" | openssl dgst -sha256 -hmac "$string_to_sign" -binary | base64 | tr -d '\n')
  fi
  text=${text//\\/\\\\}
  text=${text//\"/\\\"}
  text=${text//$'\n'/\\n}
  payload=$(printf '{"timestamp":"%s","sign":"%s","msg_type":"text","content":{"text":"%s"}}' \
    "$ts" "$sign" "$text")
  resp=$(curl -sS -m 20 -X POST -H 'Content-Type: application/json' -d "$payload" \
    "${FEISHU_WEBHOOK_URL:-}" 2>&1)
  log "feishu response: $resp"
  case "$resp" in
    *'"code":0'*|*'"StatusCode":0'*) return 0 ;;
    *) return 1 ;;
  esac
}

if [ "${1:-}" = "--test" ]; then
  send_feishu "【Wordy 证书监控测试】
这是一条来自 ${SNI} 证书监控定时任务的测试消息。
站点：${SITE}
发送时间：$(date '+%Y-%m-%d %H:%M:%S %Z')
看到这条说明飞书机器人配置正确。"
  exit $?
fi

if [ -z "$live_enddate" ]; then
  log "cannot read certificate expiry"
  send_feishu "【Wordy 证书告警】
无法获取证书有效期，线上 ${ENDPOINT} 与本地 ${CERT_FILE} 都读取失败。
站点可能不可用，请立即检查。
站点：${SITE}
时间：$(date '+%Y-%m-%d %H:%M:%S %Z')"
  exit 1
fi

expiry_epoch=$(date -d "$live_enddate" +%s 2>/dev/null)
if [ -z "$expiry_epoch" ]; then
  log "cannot parse expiry date: $live_enddate"
  exit 1
fi
now=$(date +%s)
days=$(( (expiry_epoch - now) / 86400 ))
expiry_local=$(date -d "@$expiry_epoch" '+%Y-%m-%d %H:%M:%S %Z')
log "certificate expires at $expiry_local, ${days} day(s) left (source: $source_desc)"

if [ "$days" -lt "$WARN_DAYS" ]; then
  if [ "$days" -lt 0 ]; then
    state="已过期 ${days} 天"
  else
    state="即将过期，剩余 ${days} 天"
  fi
  send_feishu "【Wordy 证书告警】
状态：${state}
到期时间：${expiry_local}
来源：${source_desc}
站点：${SITE}
请检查 ${CERT_FILE} 与 wordy-cert.timer 续期链路。"
  exit 1
fi

log "certificate healthy, no alert sent"
exit 0
