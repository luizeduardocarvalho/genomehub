#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

SERVER=${GENOMEHUB_SERVER:?set GENOMEHUB_SERVER, e.g. https://localhost:8443}
LIST=${LIST:-scripts/genomes.tsv}
WORKDIR=${WORKDIR:-tmp/seed}
ONLY=("$@")

[ -f "$LIST" ] || { echo "missing genome list: $LIST"; exit 1; }
mkdir -p "$WORKDIR"

echo "building binary..."
go build -o genomehub .
BIN=./genomehub

want() {
  [ ${#ONLY[@]} -eq 0 ] && return 0
  for a in "${ONLY[@]}"; do [ "$a" = "$1" ] && return 0; done
  return 1
}

ok=0 skip=0 fail=0
while IFS=$'\t' read -r assembly organism url || [ -n "$assembly" ]; do
  case "$assembly" in ''|\#*) continue;; esac
  want "$assembly" || continue

  if [ -z "${url:-}" ]; then
    echo "SKIP  $assembly  (no url - paste a download link in $LIST)"; skip=$((skip+1)); continue
  fi

  manifest="$WORKDIR/$assembly.manifest.json"
  if [ -f "$manifest" ]; then
    echo "SKIP  $assembly  (manifest exists; rm $manifest to redo)"; skip=$((skip+1)); continue
  fi

  echo "=== $assembly  ($organism) ==="
  raw="$WORKDIR/$assembly.download"
  fasta="$WORKDIR/$assembly.fa"

  echo "  downloading $url"
  if ! curl -fSL --retry 3 --retry-delay 5 -o "$raw" "$url"; then
    echo "  FAIL download"; rm -f "$raw"; fail=$((fail+1)); continue
  fi

  if gzip -t "$raw" 2>/dev/null; then
    echo "  decompressing"
    gunzip -c "$raw" > "$fasta"
  else
    mv "$raw" "$fasta"
  fi
  rm -f "$raw"

  echo "  importing"
  if ! "$BIN" import --fasta "$fasta" --organism "$organism" \
        --assembly "$assembly" --output "$manifest"; then
    echo "  FAIL import"; rm -f "$fasta" "$manifest"; fail=$((fail+1)); continue
  fi

  echo "  publishing -> $SERVER"
  if ! "$BIN" publish --manifest "$manifest" --server "$SERVER"; then
    echo "  FAIL publish (manifest kept for retry)"; rm -f "$fasta"; fail=$((fail+1)); continue
  fi

  rm -f "$fasta"
  echo "  done (fasta deleted, manifest kept at $manifest)"
  ok=$((ok+1))
done < "$LIST"

echo
echo "seeded: $ok   skipped: $skip   failed: $fail"
[ "$fail" -eq 0 ]
