# Deployment & Observability Bundle

Ready-to-use templates for operating GenomeHub daemons in production.

## Contents

- [`prometheus.yml`](prometheus.yml) — Prometheus scrape configuration for `node` (`:8080/metrics`), `tracker` (`:9000/metrics`), and `coordinator` (`:9100/metrics`).
- [`grafana-dashboard.json`](grafana-dashboard.json) — Importable Grafana dashboard covering swarm peers, indexed hashes, request/egress rates, BadgerDB store tiers, and coordinator job states.
- [`systemd/`](systemd/) — Hardened, non-root systemd unit files (`NoNewPrivileges`, `ProtectSystem=strict`, `PrivateTmp`):
  - `genomehub-node.service`
  - `genomehub-tracker.service`
  - `genomehub-coordinator.service`

## Quick install (systemd)

```bash
sudo useradd --system --home-dir /var/lib/genomehub --shell /usr/sbin/nologin genomehub
sudo mkdir -p /var/lib/genomehub/catalog /var/lib/genomehub/mems /etc/genomehub
sudo chown -R genomehub:genomehub /var/lib/genomehub /etc/genomehub
sudo chmod 0750 /etc/genomehub

# Generate node identity and write /etc/genomehub/node.env (chmod 0600)
sudo -u genomehub genomehub keygen --out /etc/genomehub/id
sudo cp deploy/systemd/genomehub-*.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now genomehub-tracker genomehub-node
```

## Prometheus & Grafana

1. Point Prometheus at `deploy/prometheus.yml` (adjust target hostnames/ports for your environment).
2. In Grafana, choose **Dashboards → Import** and upload `deploy/grafana-dashboard.json`.
