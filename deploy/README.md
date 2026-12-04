# Deployment & Observability Bundle

Ready-to-use templates for operating GenomeHub daemons in production.

## Contents

- [`docker-compose.yml`](docker-compose.yml) - Turnkey local/lab stack launching `tracker` (`:9000`), `node` (`:8080`), `coordinator` (`:9100`), `prometheus` (`:9090`), and `grafana` (`:3000`) with auto-provisioned dashboards.
- [`prometheus.yml`](prometheus.yml) / [`prometheus.compose.yml`](prometheus.compose.yml) - Prometheus scrape configurations for bare-metal/systemd and Docker Compose deployments.
- [`grafana-dashboard.json`](grafana-dashboard.json) & [`grafana/provisioning/`](grafana/provisioning/) - Pre-provisioned Grafana dashboard covering swarm peers, indexed hashes, request/egress rates, BadgerDB store tiers, and coordinator job states.
- [`systemd/`](systemd/) - Hardened, non-root systemd unit files (`NoNewPrivileges`, `ProtectSystem=strict`, `PrivateTmp`):
  - `genomehub-node.service`
  - `genomehub-tracker.service`
  - `genomehub-coordinator.service`

## Quickstart (Docker Compose)

```bash
# Build from the local checkout and start the full stack
GENOMEHUB_TOKEN=$(openssl rand -hex 16) docker compose -f deploy/docker-compose.yml up --build

# Or use the published GHCR image without building locally:
GENOMEHUB_IMAGE=ghcr.io/luizeduardocarvalho/genomehub:latest \
  docker compose -f deploy/docker-compose.yml up --no-build
```

Exposed endpoints:
- **Node API & metrics**: `http://localhost:8080`
- **Tracker API & metrics**: `http://localhost:9000`
- **Coordinator API & metrics**: `http://localhost:9100`
- **Prometheus**: `http://localhost:9090`
- **Grafana**: `http://localhost:3000` (default `admin` / `admin`; the **GenomeHub Operations** dashboard loads automatically)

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
