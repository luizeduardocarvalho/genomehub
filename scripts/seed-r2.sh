#!/usr/bin/env bash
# Seed an R2 static mirror with reference genomes. For each row in the genome
# list, run the full publish pipeline on this box, ONE genome at a time:
#
#   download FASTA -> import (segment store) -> mirror (static tree)
#     -> rclone copy to R2 -> delete everything local
#
# There is no origin process anymore: clients read straight from R2/CDN. Each
# genome uses its OWN throwaway segment store, so peak disk stays at roughly one
# genome (good for a small-RAM/small-disk server). The published manifest is the
# done-marker: a re-run skips genomes already mirrored.
#
# Usage:
#   RCLONE_REMOTE=r2:genome-hub SIGN_KEY=~/origin.key scripts/seed-r2.sh
#   RCLONE_REMOTE=r2:genome-hub SIGN_KEY=~/origin.key scripts/seed-r2.sh R64-1-1 lambda
#
# Env:
#   RCLONE_REMOTE  rclone destination, e.g. r2:genome-hub        (required)
#   SIGN_KEY       ed25519 private key from `keygen` (reuse the origin's)  (required)
#   LIST           tsv path (default scripts/genomes-models.tsv)
#   WORKDIR        scratch dir (default tmp/seed)
#   BUDGET_GB      abort before bucket exceeds this (default 9 — free tier is 10)
#   BIN            genomehub binary (default: build from source)
set -euo pipefail
cd "$(dirname "$0")/.."

RCLONE_REMOTE=${RCLONE_REMOTE:?set RCLONE_REMOTE, e.g. r2:genome-hub}
SIGN_KEY=${SIGN_KEY:-}                 # optional: ed25519 key from `keygen`; empty = unsigned
LIST=${LIST:-scripts/genomes-models.tsv}
WORKDIR=${WORKDIR:-tmp/seed}
BUDGET_GB=${BUDGET_GB:-9}
ONLY=("$@")

[ -f "$LIST" ] || { echo "missing genome list: $LIST"; exit 1; }
command -v rclone >/dev/null || { echo "rclone not installed"; exit 1; }
# sign only when a key is given; empty SIGN_KEY publishes unsigned manifests
if [ -n "$SIGN_KEY" ]; then
  [ -f "$SIGN_KEY" ] || { echo "missing sign key: $SIGN_KEY"; exit 1; }
  echo "signing: enabled ($SIGN_KEY)"
else
  echo "signing: disabled (unsigned manifests; matches an unsigned bucket)"
fi
do_mirror() {  # do_mirror <store> <catalog> <out>
  if [ -n "$SIGN_KEY" ]; then
    "$BIN" --store "$1" mirror --catalog "$2" --out "$3" --sign-key "$SIGN_KEY"
  else
    "$BIN" --store "$1" mirror --catalog "$2" --out "$3"
  fi
}
mkdir -p "$WORKDIR/manifests"

# single-instance guard: a second copy on the same WORKDIR would fight over the
# per-genome Badger store lock and stall the run. Take an exclusive lock on the
# WORKDIR and refuse to start if another seed is already holding it.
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

# current bucket usage in bytes (0 if bucket empty / new)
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

  # done-marker: a published manifest kept locally means we already mirrored it
  marker="$WORKDIR/manifests/$assembly.manifest.json"
  if [ -f "$marker" ]; then
    echo "SKIP  $assembly  (already published; rm $marker to redo)"; skip=$((skip+1)); continue
  fi

  cur=$(used)
  if [ "$cur" -ge "$budget_bytes" ]; then
    echo "STOP  bucket at $(( cur/1000/1000 )) MB >= ${BUDGET_GB} GB budget; not publishing more"; break
  fi

  echo "=== $assembly  ($organism)  [bucket: $(( cur/1000/1000 )) MB] ==="
  store="$WORKDIR/store-$assembly"      # throwaway per-genome store
  cat="$WORKDIR/cat-$assembly"          # single-manifest catalog dir
  out="$WORKDIR/out-$assembly"          # static tree to upload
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
  # registry.json from a single-genome mirror lists only this genome; exclude it
  # and rebuild the full catalog once at the end. pubkey is constant — fine to
  # re-upload. Everything else (segments, manifest, sig) is content-addressed.
  if ! rclone copy --transfers 4 --exclude /registry.json "$out" "$RCLONE_REMOTE"; then
    echo "  FAIL upload (kept nothing; safe to re-run)"; rm -rf "$store" "$cat" "$out"; rm -f "$fasta"; fail=$((fail+1)); continue
  fi

  cp "$cat/$assembly.manifest.json" "$marker"   # mark done
  rm -rf "$store" "$cat" "$out"; rm -f "$fasta"  # reclaim disk
  echo "  done"
  ok=$((ok+1))
done < "$LIST"

# Rebuild the bucket-wide registry.json from every published manifest (same
# shape as GET /registry / a full mirror), so the static front-end lists all
# genomes — not just the last one uploaded.
echo "rebuilding registry.json from $(ls "$WORKDIR/manifests"/*.manifest.json 2>/dev/null | wc -l | tr -d ' ') manifest(s)"
python3 - "$WORKDIR/manifests" "$WORKDIR/registry.json" <<'PY'
import sys, json, glob, os
src, dst = sys.argv[1], sys.argv[2]
reg = []
for p in sorted(glob.glob(os.path.join(src, "*.manifest.json"))):
    m = json.load(open(p))
    segs = sum(len(c.get("segments") or []) for c in (m.get("chromosomes") or []))
    reg.append({
        "assembly": m["assembly"], "organism": m.get("organism", ""),
        "version": m.get("version", 0), "segments": segs,
        "bases": m.get("total_bases", 0), "kind": "manifest",
    })
json.dump(reg, open(dst, "w"), indent=2)
print(f"  {len(reg)} entries")
PY
if [ -s "$WORKDIR/registry.json" ]; then
  rclone copyto "$WORKDIR/registry.json" "$RCLONE_REMOTE/registry.json"
fi

echo
echo "published: $ok   skipped: $skip   failed: $fail   bucket now: $(( $(used)/1000/1000 )) MB"
[ "$fail" -eq 0 ]
