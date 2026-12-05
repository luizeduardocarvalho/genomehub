#!/usr/bin/env bash
# Spike helper (macOS): registers a minimal genomehub:// URL handler app bundle
# under ~/Applications/GenomeHubAgentSpike.app that forwards URLs to
# `genomehub agent open-url "<url>"`.
#
# Usage:
#   make build-beta
#   scripts/spike-macos-url-handler.sh ./genomehub
set -euo pipefail

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "This spike helper is for macOS (Darwin) only." >&2
  exit 1
fi

BIN_PATH="${1:-$(command -v genomehub || true)}"
if [[ -z "${BIN_PATH}" || ! -x "${BIN_PATH}" ]]; then
  echo "Usage: $0 /path/to/beta-genomehub-binary" >&2
  echo "Tip: run 'make build-beta' first, then '$0 ./genomehub'." >&2
  exit 1
fi
BIN_ABS="$(cd "$(dirname "${BIN_PATH}")" && pwd)/$(basename "${BIN_PATH}")"

APP_DIR="${HOME}/Applications/GenomeHubAgentSpike.app"
mkdir -p "${HOME}/Applications"
rm -rf "${APP_DIR}"

SCRIPT_TMP="$(mktemp /tmp/gh-handler-XXXXXX.applescript)"
trap 'rm -f "${SCRIPT_TMP}"' EXIT

cat >"${SCRIPT_TMP}" <<EOF
on open location this_URL
  do shell script "${BIN_ABS} agent open-url --launch-terminal " & quoted form of this_URL & " >/dev/null 2>&1 &"
end open location
EOF

osacompile -o "${APP_DIR}" "${SCRIPT_TMP}"

PLIST="${APP_DIR}/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Add :CFBundleIdentifier string dev.genomehub.agent.spike" "${PLIST}" 2>/dev/null || \
  /usr/libexec/PlistBuddy -c "Set :CFBundleIdentifier dev.genomehub.agent.spike" "${PLIST}"
/usr/libexec/PlistBuddy -c "Add :LSBackgroundOnly bool true" "${PLIST}" 2>/dev/null || true
/usr/libexec/PlistBuddy -c "Add :CFBundleURLTypes array" "${PLIST}" 2>/dev/null || true
/usr/libexec/PlistBuddy -c "Add :CFBundleURLTypes:0 dict" "${PLIST}" 2>/dev/null || true
/usr/libexec/PlistBuddy -c "Add :CFBundleURLTypes:0:CFBundleURLName string GenomeHub Agent URL" "${PLIST}"
/usr/libexec/PlistBuddy -c "Add :CFBundleURLTypes:0:CFBundleURLSchemes array" "${PLIST}"
/usr/libexec/PlistBuddy -c "Add :CFBundleURLTypes:0:CFBundleURLSchemes:0 string genomehub" "${PLIST}"

LSREGISTER="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
if [[ -x "${LSREGISTER}" ]]; then
  "${LSREGISTER}" -f "${APP_DIR}"
fi

echo "Registered genomehub:// handler at ${APP_DIR} -> ${BIN_ABS}"
echo "Test with: open 'genomehub://start'"
