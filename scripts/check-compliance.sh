#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

failures=0

fail() {
  echo "[FAIL] $1" >&2
  failures=$((failures + 1))
}

echo "Checking AGPL-3.0 licensing, upstream attribution, and repository hygiene..."

# 1. Required AGPL-3.0 LICENSE and upstream QuantumNous NOTICE files.
for lic in LICENSE server/LICENSE console/LICENSE; do
  if [[ ! -s "$lic" ]] || ! grep -q "GNU AFFERO GENERAL PUBLIC LICENSE" "$lic"; then
    fail "$lic is missing or does not contain GNU AFFERO GENERAL PUBLIC LICENSE"
  fi
done

for notice in NOTICE server/NOTICE; do
  if [[ ! -s "$notice" ]] || ! grep -q "QuantumNous/new-api" "$notice"; then
    fail "$notice is missing or does not attribute upstream QuantumNous/new-api"
  fi
done

# 2. No local environment secret files should exist in the repository tree.
if env_hits="$(find . -maxdepth 4 -not -path './.git/*' -not -path '*/node_modules/*' \( -name '.env' -o \( -name '.env.*' ! -name '.env.example' \) -o -name '.dev.vars' -o -name '.dev.vars.*' \) 2>/dev/null || true)"; [[ -n "$env_hits" ]]; then
  fail "Unexpected local environment file found:"
  echo "$env_hits" >&2
fi

# 3. Removed reverse-channel UI references must not return to console/src/.
if [[ -d console/src ]]; then
  CONSOLE_REVERSE_PATTERN='claude_web_cpa_compat|codex_execution_engine|codex_bps_enabled|CodexOAuthModal|CodexManualKeyModal|CodexUsageModal|CursorAccountImportModal|setShowCursorImportModal|GrokBuildOAuthModal|ImageAccountPoolModal|LeonardoLoginImport|NotionConnect|NotionAccountView|SIWCChannelModal'
  if hits="$(grep -rnE "$CONSOLE_REVERSE_PATTERN" console/src/ 2>/dev/null || true)"; [[ -n "$hits" ]]; then
    fail "Removed reverse-channel UI reference found in console/src/:"
    echo "$hits" >&2
  fi
fi

# 4. Removed reverse-engineered channels and non-BeefTV internal paths must not return.
FORBIDDEN_PATHS=(
  "server/relay/channel/chatgpt_web"
  "server/relay/channel/claude_web"
  "server/relay/channel/codex"
  "server/relay/channel/cpa_compat"
  "server/relay/channel/cpa_runtime"
  "server/relay/channel/cursor_agent"
  "server/relay/channel/cursor_agent_v1"
  "server/relay/channel/grok_build"
  "server/relay/channel/kiro"
  "server/relay/channel/notion"
  "server/relay/channel/task/grok_build"
  "server/relay/channel/gpt_image/adaptor.go"
  "server/relay/channel/gpt_image/oauth_key.go"
  "server/relay/channel/gpt_image/async_worker.go"
  "server/internal/cursorbridge"
  "server/internal/cursorcatalog"
  "server/internal/cursornative"
  "server/internal/notion"
  "server/service/claudesafeguards"
  "server/service/account_pool.go"
  "server/controller/beefman_todo_extract.go"
  "server/controller/beefman_todo_window.go"
  "server/controller/beefex_client_credentials.go"
  "server/controller/beefex_groups.go"
  "server/controller/wb_provisioning.go"
  "server/controller/wb_artifacts.go"
  "server/controller/siwc.go"
  "server/web/public"
  "server/web/src"
  "console/src/components/table/channels/modals/CodexManualKeyModal.jsx"
  "console/src/components/table/channels/modals/CodexOAuthModal.jsx"
  "console/src/components/table/channels/modals/CodexUsageModal.jsx"
  "console/src/components/table/channels/modals/CursorAccountImportModal.jsx"
  "console/src/components/table/channels/modals/GrokBuildOAuthModal.jsx"
  "console/src/components/table/channels/modals/ImageAccountPoolModal.jsx"
  "console/src/components/table/channels/modals/LeonardoLoginImport.jsx"
  "console/src/components/table/channels/modals/NotionAccountView.jsx"
  "console/src/components/table/channels/modals/NotionConnect.jsx"
  "console/src/components/table/channels/modals/SIWCChannelModal.jsx"
  "console/src/components/table/channels/modals/kiroCredentialInput.js"
  "console/src/components/table/channels/modals/notionAccount.js"
  "console/src/components/table/channels/modals/notionConnection.js"
  "console/src/helpers/imageAccountPool.js"
  "console/src/helpers/leonardoLogin.js"
)

for path in "${FORBIDDEN_PATHS[@]}"; do
  if [[ -e "$path" ]]; then
    fail "Forbidden path exists: $path"
  fi
done

if [[ "$failures" -gt 0 ]]; then
  echo "Compliance check FAILED with $failures issue(s)." >&2
  exit 1
fi

echo "Compliance check PASSED (0 issues)."
