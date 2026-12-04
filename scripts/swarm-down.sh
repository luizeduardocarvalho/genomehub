#!/usr/bin/env bash
cd "$(dirname "$0")/.."

if [ -f sim/swarm.pids ]; then
  while read -r p; do [ -n "$p" ] && kill -INT "$p" 2>/dev/null || true; done <sim/swarm.pids
  sleep 2
  while read -r p; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done <sim/swarm.pids
  rm -f sim/swarm.pids
fi
echo "swarm down"
