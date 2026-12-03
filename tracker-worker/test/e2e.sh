#!/usr/bin/env bash
# End-to-end test of the Worker tracker in Cloudflare's own runtime (`wrangler
# dev`, local workerd) driven by real genomehub binaries: a signed seeder
# announces, a downloader fetches through it, Bloom announces work, leaving
# empties the swarm, and unsigned or forged requests are refused.
#
#   tracker-worker/test/e2e.sh [path/to/genomehub]
#
# Without an argument the binary is built from this checkout.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORKER="$(dirname "$HERE")"
REPO="$(dirname "$WORKER")"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/gh-tracker-e2e.XXXXXX")"
PIDS=()
cleanup() {
  for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done
  wait 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

GH="${1:-}"
if [ -z "$GH" ]; then
  GH="$WORK/genomehub"
  (cd "$REPO" && go build -o "$GH" .)
fi

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
TRACKER_PORT=$(free_port); ORIGIN_PORT=$(free_port); PEER_PORT=$(free_port)
TRACKER="http://127.0.0.1:$TRACKER_PORT"
ORIGIN="http://127.0.0.1:$ORIGIN_PORT"
PEER="http://127.0.0.1:$PEER_PORT"
export GENOMEHUB_CONFIG="$WORK/no-config.json" GENOMEHUB_NO_UPDATE_CHECK=1

pass() { printf '  \033[32mok\033[0m  %s\n' "$1"; }
fail() { printf '  \033[31mFAIL\033[0m %s\n' "$1"; [ -f "$WORK/wrangler.log" ] && tail -30 "$WORK/wrangler.log"; exit 1; }
wait_http() { for _ in $(seq 1 120); do curl -sf -o /dev/null "$1" && return 0; sleep 0.5; done; fail "timed out waiting for $1"; }
wait_nodes() { # wait_nodes <jq-ish python predicate on the /nodes list>
  for _ in $(seq 1 60); do
    if curl -sf "$TRACKER/nodes" | python3 -c "import json,sys; n=json.load(sys.stdin); sys.exit(0 if ($1) else 1)"; then return 0; fi
    sleep 0.5
  done
  fail "tracker /nodes never satisfied: $1 (got $(curl -s "$TRACKER/nodes"))"
}

echo "genome tracker e2e (work dir $WORK)"

# A synthetic genome, imported into a store that both the origin and the peer copy.
python3 - "$WORK/E2E.fa" <<'PY'
import random, sys
random.seed(7)
with open(sys.argv[1], "w") as f:
    for name, n in (("chr1", 600_000), ("chr2", 400_000)):
        f.write(f">{name}\n")
        seq = "".join(random.choice("ACGT") for _ in range(n))
        for i in range(0, n, 80):
            f.write(seq[i:i + 80] + "\n")
PY
mkdir -p "$WORK/catalog"
"$GH" --store "$WORK/seed/segments" import --fasta "$WORK/E2E.fa" --assembly E2E \
  --output "$WORK/catalog/E2E.manifest.json" --min-chunk 16384 --max-chunk 65536 >/dev/null 2>&1
cp -R "$WORK/seed" "$WORK/origin"
cp -R "$WORK/seed" "$WORK/peer"
SEGMENTS=$(python3 -c "import json; m=json.load(open('$WORK/catalog/E2E.manifest.json')); print(len({s['hash'] for c in m['chromosomes'] for s in c['segments']}))")
[ "$SEGMENTS" -gt 10 ] || fail "fixture has only $SEGMENTS segments"
pass "fixture genome with $SEGMENTS segments"

# The Worker in local workerd, with production settings (identity + verification on).
(cd "$WORKER" && npx wrangler dev --port "$TRACKER_PORT" --ip 127.0.0.1 --show-interactive-dev-session=false >"$WORK/wrangler.log" 2>&1) &
PIDS+=($!)
wait_http "$TRACKER/healthz"
[ "$(curl -s "$TRACKER/healthz")" = "ok" ] || fail "healthz"
pass "worker up at $TRACKER"

"$GH" --store "$WORK/origin/segments" serve --addr "127.0.0.1:$ORIGIN_PORT" --catalog "$WORK/catalog" >"$WORK/origin.log" 2>&1 &
PIDS+=($!)
wait_http "$ORIGIN/healthz"

# Unsigned and forged announces are refused.
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$TRACKER/announce" -d "{\"node_id\":\"x\",\"address\":\"$PEER\",\"hashes\":[\"ab\"]}")
[ "$code" = 401 ] || fail "unsigned announce returned $code, want 401"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$TRACKER/announce" -d '{"node_id":"x","address":"http://169.254.169.254"}')
[ "$code" = 400 ] || fail "metadata-IP announce returned $code, want 400"
pass "unsigned (401) and link-local (400) announces refused"

# A signed seeder announces exact hashes.
"$GH" keygen --out "$WORK/node" >/dev/null 2>&1
NODE_ID=$(cat "$WORK/node.pub")
start_peer() { # start_peer <bloom-threshold>
  "$GH" --store "$WORK/peer/segments" node --addr "127.0.0.1:$PEER_PORT" --advertise "$PEER" --catalog "$WORK/catalog" \
    --tracker "$TRACKER" --identity "$WORK/node.key" --heartbeat 2s --bloom-threshold "$1" >"$WORK/peer.log" 2>&1 &
  PEER_PID=$!
  PIDS+=($PEER_PID)
}
start_peer 0
wait_nodes "len(n)==1 and n[0]['online'] and n[0]['held']==$SEGMENTS and n[0]['node_id']=='$NODE_ID'"
pass "signed seeder announced $SEGMENTS segments (identity + spot check passed)"

curl -s -D "$WORK/h" -o /dev/null "$TRACKER/nodes"
grep -qi '^access-control-allow-origin: \*' "$WORK/h" || fail "GET /nodes lacks CORS for the portal"
pass "GET /nodes carries CORS for the portal"

download() { # download <label>; echoes "<from peers> <from origin>"
  rm -rf "$WORK/client"
  local out
  out=$("$GH" --store "$WORK/client/segments" download E2E --server "$ORIGIN" --tracker "$TRACKER" --output "$WORK/out.fa" 2>&1) || { echo "$out"; fail "download ($1)"; }
  cmp -s <(grep -v '^>' "$WORK/out.fa" | tr -d '\n') <(grep -v '^>' "$WORK/E2E.fa" | tr -d '\n') || fail "download ($1) is not the original sequence"
  echo "$out" | python3 -c "import re,sys; m=re.search(r'(\d+) from peers, (\d+) from origin', sys.stdin.read()); print(m.group(1), m.group(2)) if m else sys.exit(1)" || fail "no sources line ($1)"
}
read -r P O < <(download exact)
[ "$P" = "$SEGMENTS" ] && [ "$O" = 0 ] || fail "exact announce: $P from peers, $O from origin; want $SEGMENTS/0"
pass "download: all $SEGMENTS segments from the peer, 0 from the origin"

# Leaving empties the swarm, and downloads go straight to the origin.
kill -TERM "$PEER_PID"; wait "$PEER_PID" 2>/dev/null || true
wait_nodes "len(n)==0"
read -r P O < <(download empty)
[ "$P" = 0 ] && [ "$O" = "$SEGMENTS" ] || fail "empty swarm: $P from peers, $O from origin"
pass "after leave: swarm empty, all segments from the origin"

# Bloom filter announces.
start_peer 1
wait_nodes "len(n)==1 and n[0]['online'] and n[0]['held']==$SEGMENTS"
read -r P O < <(download bloom)
[ "$P" = "$SEGMENTS" ] && [ "$O" = 0 ] || fail "bloom announce: $P from peers, $O from origin"
pass "Bloom-filter announce: all segments from the peer"

# The legacy per-hash route still answers for older clients.
HASH=$(python3 -c "import json; m=json.load(open('$WORK/catalog/E2E.manifest.json')); print(m['chromosomes'][0]['segments'][0]['hash'].removeprefix('blake3:'))")
curl -s "$TRACKER/peers/$HASH" | grep -q "\"$PEER\"" || fail "GET /peers/{hash}"
pass "GET /peers/{hash} (pre-0.7 clients) answers"

curl -s "$TRACKER/metrics" | grep -q 'genomehub_tracker_nodes{state="online"} 1' || fail "metrics"
pass "metrics"
echo "all tracker e2e checks passed"
