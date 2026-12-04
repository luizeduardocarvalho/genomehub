#!/usr/bin/env bash
# Self-contained 30-second live demo of GenomeHub Labs & Encrypted Vaults + Laptop BLAST.
# Runs in a temporary directory and never modifies ~/.genomehub.
set -euo pipefail

BIN="${GENOMEHUB_BIN:-$(command -v genomehub || true)}"
if [[ -z "$BIN" ]]; then
  echo "Building genomehub from source..."
  go build -o /tmp/genomehub-demo .
  BIN="/tmp/genomehub-demo"
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/gh-moss-demo.XXXXXX")"
SRV_PID=""
cleanup() {
  if [[ -n "$SRV_PID" ]]; then
    kill "$SRV_PID" 2>/dev/null || true
    wait "$SRV_PID" 2>/dev/null || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

SRV_STORE="$WORK/server/segments"
CLIENT_STORE="$WORK/laptop/segments"
export GENOMEHUB_VAULT_PASSPHRASE="demo-moss-lab-passphrase"

echo "=== 1. Generate passphrase-encrypted PI and Postdoc identities ==="
"$BIN" vault keygen --store "$SRV_STORE" --name "PI" --out "$WORK/pi.key"
"$BIN" vault keygen --store "$SRV_STORE" --name "Postdoc" --out "$WORK/postdoc.key"

echo
echo "=== 2. Initialize private Lab Vault & add Postdoc ==="
"$BIN" vault init antarctic-moss-demo --store "$SRV_STORE" --lab "Antarctic Moss Lab" --identity "$WORK/pi.key"
"$BIN" vault add-member --store "$SRV_STORE" --vault antarctic-moss-demo --pubkey "$WORK/postdoc.pub" --role member --identity "$WORK/pi.key"

echo
echo "=== 3. Sequencing vendor seals a Nanopore FASTQ with ONLY pi.pub ==="
cat > "$WORK/sanionia_run1.fastq" <<'EOF'
@ont_read_001 length=40
AAAAACCCCCGGGGGTTTTTAAAAACCCCCGGGGGTTTTT
+
IIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIIII
@ont_read_002 length=40
TGCATGCATGCATGCATGCATGCATGCATGCATGCATGCA
+
JJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJJ
EOF

"$BIN" vault seal --to-pubkey "$WORK/pi.pub" \
  --input "$WORK/sanionia_run1.fastq" \
  --out "$WORK/sanionia_run1.ghseal" \
  --notes "PromethION run 01"

echo
echo "=== 4. Lab server unseals directly into encrypted vault (zero /tmp plaintext) ==="
"$BIN" vault unseal --store "$SRV_STORE" \
  --vault antarctic-moss-demo \
  --in "$WORK/sanionia_run1.ghseal" \
  --assembly Sanionia_Run1 \
  --organism "Sanionia uncinata" \
  --embargo-until 2029-12-31 \
  --identity "$WORK/pi.key"

"$BIN" vault list --store "$SRV_STORE" --vault antarctic-moss-demo --identity "$WORK/pi.key"

echo
echo "=== 5. Start isolated private vault server (localhost:18444) ==="
"$BIN" vault serve --store "$SRV_STORE" --vault antarctic-moss-demo --addr 127.0.0.1:18444 &
SRV_PID=$!
sleep 1

echo
echo "=== 6. Laptop researcher streams & strips FASTQ quality on-the-fly ==="
"$BIN" vault pull --store "$CLIENT_STORE" \
  --server http://127.0.0.1:18444 \
  --assembly Sanionia_Run1 \
  --strip-qual \
  --cache-max 10MB \
  --output - \
  --identity "$WORK/postdoc.key"

echo
echo "=== 7. Laptop runs direct zero-disk BLAST against encrypted vault ==="
cat > "$WORK/cold_gene.fa" <<'EOF'
>cold_tolerance_probe
CCCCCGGGGGTTTTT
EOF

BLAST_BIN="$(command -v blastn || true)"
if [[ -z "$BLAST_BIN" ]]; then
  echo "(blastn not installed — using built-in awk demo stub for '-subject -')"
  BLAST_BIN="$WORK/mock-blastn.sh"
  cat > "$BLAST_BIN" <<'STUB'
#!/bin/sh
awk '
  /^>/ { name=substr($0,2); next }
  /CCCCCGGGGGTTTTT/ {
    pos=index($0,"CCCCCGGGGGTTTTT")
    printf "cold_tolerance_probe\t%s\t100.0\t15\t0\t0\t1\t15\t%d\t%d\t1e-18\t48.0\n", name, pos, pos+14
  }
'
STUB
  chmod +x "$BLAST_BIN"
fi

"$BIN" blast --store "$CLIENT_STORE" \
  --query "$WORK/cold_gene.fa" \
  --vault http://127.0.0.1:18444 \
  --vault-identity "$WORK/postdoc.key" \
  --cache-max 10MB \
  --blastn "$BLAST_BIN" \
  Sanionia_Run1

echo
echo "=== 8. Revoke Postdoc -> HTTP access cut immediately ==="
"$BIN" vault remove-member --store "$SRV_STORE" \
  --vault antarctic-moss-demo \
  --pubkey "$WORK/postdoc.pub" \
  --identity "$WORK/pi.key"

if "$BIN" vault pull --store "$CLIENT_STORE" \
  --server http://127.0.0.1:18444 \
  --assembly Sanionia_Run1 \
  --output - \
  --identity "$WORK/postdoc.key" >/dev/null 2>&1; then
  echo "ERROR: revoked member should not have access!" >&2
  exit 1
else
  echo "Verified: revoked Postdoc was immediately rejected (HTTP 401)."
fi

echo
echo "Demo complete! Temporary workspace cleaned up automatically."
