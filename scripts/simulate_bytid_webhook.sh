#!/usr/bin/env bash
# Sends a correctly signed Bytid "kyc.completed" webhook to a running PaySplit server.
# Usage: BYTID_WEBHOOK_SECRET=whsec_... ./scripts/simulate_bytid_webhook.sh <session_reference> [base_url]
#
# PaySplit never trusts the webhook body: it re-reads the result from Bytid's API, so this
# cannot verify anyone on its own. It is for checking signature handling and routing.
set -euo pipefail

REFERENCE="${1:?usage: $0 <session_reference like ps-kyc-...> [base_url]}"
BASE_URL="${2:-http://localhost:8080/api/v1}"
: "${BYTID_WEBHOOK_SECRET:?set BYTID_WEBHOOK_SECRET}"

EVENT_ID="evt_local_$(date +%s)"
BODY=$(printf '{"id":"%s","type":"kyc.completed","created_at":"%s","environment":"test","data":{"reference":"%s"}}' \
  "$EVENT_ID" "$(date -u +%Y-%m-%dT%H:%M:%S.000Z)" "$REFERENCE")
TS=$(date +%s)
SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$BYTID_WEBHOOK_SECRET" -hex | sed 's/^.* //')

curl -sS -X POST "$BASE_URL/webhooks/bytid" \
  -H "Content-Type: application/json" \
  -H "Bytid-Signature: t=$TS,v1=$SIG" \
  -H "Bytid-Event: kyc.completed" \
  -H "Bytid-Event-Id: $EVENT_ID" \
  --data "$BODY"
echo
