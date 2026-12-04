#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

RCLONE_REMOTE=${RCLONE_REMOTE:?set RCLONE_REMOTE, e.g. r2:genome-hub}
SIGN_KEY=${SIGN_KEY:-}
LIST=${LIST:-scripts/genomes-models.tsv}
WORKDIR=${WORKDIR:-tmp/seed}
BUDGET_GB=${BUDGET_GB:-9}
ONLY=("$@")

[ -f "$LIST" ] || { echo "missing genome list: $LIST"; exit 1; }
command -v rclone >/dev/null || { echo "rclone not installed"; exit 1; }
if [ -n "$SIGN_KEY" ]; then
  [ -f "$SIGN_KEY" ] || { echo "missing sign key: $SIGN_KEY"; exit 1; }
  echo "signing: enabled ($SIGN_KEY)"
else
  echo "signing: disabled (unsigned manifests; matches an unsigned bucket)"
fi
do_mirror() {
  if [ -n "$SIGN_KEY" ]; then
    "$BIN" --store "$1" mirror --catalog "$2" --out "$3" --sign-key "$SIGN_KEY"
  else
    "$BIN" --store "$1" mirror --catalog "$2" --out "$3"
  fi
}
mkdir -p "$WORKDIR/manifests"

exec 9>"$WORKDIR/.seed.lock"
if ! flock -n 9; then
  echo "another seed-r2.sh is already running on $WORKDIR; refusing to start"
  exit 1
fi

if [ -z "${BIN:-}" ]; then
  echo "building binary..."
  go build -o "$WORKDIR/genomehub" .
  BIN="$WORKDIR/genomehub"
fi

used() { rclone size --json "$RCLONE_REMOTE" 2>/dev/null | sed -n 's/.*"bytes":\([0-9]*\).*/\1/p' || echo 0; }
budget_bytes=$(( BUDGET_GB * 1000 * 1000 * 1000 ))

want() {
  [ ${#ONLY[@]} -eq 0 ] && return 0
  for a in "${ONLY[@]}"; do [ "$a" = "$1" ] && return 0; done
  return 1
}

ok=0 skip=0 fail=0
while IFS=$'\t' read -r assembly organism url || [ -n "$assembly" ]; do
  case "$assembly" in ''|\#*) continue;; esac
  want "$assembly" || continue
  [ -z "${url:-}" ] && { echo "SKIP  $assembly  (no url)"; skip=$((skip+1)); continue; }

  marker="$WORKDIR/manifests/$assembly.manifest.json"
  if [ -f "$marker" ]; then
    echo "SKIP  $assembly  (already published; rm $marker to redo)"; skip=$((skip+1)); continue
  fi

  cur=$(used)
  if [ "$cur" -ge "$budget_bytes" ]; then
    echo "STOP  bucket at $(( cur/1000/1000 )) MB >= ${BUDGET_GB} GB budget; not publishing more"; break
  fi

  echo "=== $assembly  ($organism)  [bucket: $(( cur/1000/1000 )) MB] ==="
  store="$WORKDIR/store-$assembly"
  cat="$WORKDIR/cat-$assembly"
  out="$WORKDIR/out-$assembly"
  raw="$WORKDIR/$assembly.dl"
  fasta="$WORKDIR/$assembly.fa"
  rm -rf "$store" "$cat" "$out"; mkdir -p "$cat"

  echo "  downloading"
  if ! curl -fSL --retry 3 --retry-delay 5 -o "$raw" "$url"; then
    echo "  FAIL download"; rm -f "$raw"; fail=$((fail+1)); continue
  fi
  if gzip -t "$raw" 2>/dev/null; then gunzip -c "$raw" > "$fasta"; else mv "$raw" "$fasta"; fi
  rm -f "$raw"

  echo "  importing"
  if ! "$BIN" --store "$store" import --fasta "$fasta" --organism "$organism" \
        --assembly "$assembly" --output "$cat/$assembly.manifest.json"; then
    echo "  FAIL import"; rm -rf "$store" "$cat"; rm -f "$fasta"; fail=$((fail+1)); continue
  fi

  echo "  mirroring"
  if ! do_mirror "$store" "$cat" "$out"; then
    echo "  FAIL mirror"; rm -rf "$store" "$cat" "$out"; rm -f "$fasta"; fail=$((fail+1)); continue
  fi

  echo "  uploading -> $RCLONE_REMOTE"
  if ! rclone copy --transfers 4 --exclude /registry.json "$out" "$RCLONE_REMOTE"; then
    echo "  FAIL upload (kept nothing; safe to re-run)"; rm -rf "$store" "$cat" "$out"; rm -f "$fasta"; fail=$((fail+1)); continue
  fi

  cp "$cat/$assembly.manifest.json" "$marker"
  rm -rf "$store" "$cat" "$out"; rm -f "$fasta"
  echo "  done"
  ok=$((ok+1))
done < "$LIST"

echo "rebuilding catalog metadata from $(ls "$WORKDIR/manifests"/*.manifest.json 2>/dev/null | wc -l | tr -d ' ') manifest(s)"
meta="$WORKDIR/meta"
rm -rf "$meta"
if [ -n "$SIGN_KEY" ]; then
  "$BIN" mirror --catalog "$WORKDIR/manifests" --out "$meta" --metadata-only --sign-key "$SIGN_KEY"
else
  "$BIN" mirror --catalog "$WORKDIR/manifests" --out "$meta" --metadata-only
fi
rclone copy --transfers 8 "$meta" "$RCLONE_REMOTE"

echo
echo "published: $ok   skipped: $skip   failed: $fail   bucket now: $(( $(used)/1000/1000 )) MB"
[ "$fail" -eq 0 ]
