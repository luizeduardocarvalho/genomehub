# Deploy a GenomeHub swarm (one free VM)

> **Note:** The reference deployment runs no VM. Content comes from a static
> Cloudflare R2 mirror ([deploy-mirror.md](deploy-mirror.md)) and the tracker is a
> Cloudflare Worker ([deploy-tracker.md](deploy-tracker.md)). Use this guide to
> self-host a live origin node + `genomehub tracker` on your own VM instead.

A complete swarm needs two always-on processes — a **tracker** (hash → peers
index) and at least one **seeder node** holding the full catalog (nodes are
caches; something must always have the data). Both fit on a single free VM.

This runbook targets **Oracle Cloud Always-Free** (Ampere ARM, Ubuntu) with a
hostname like `origin.example.org`. One hostname serves both services on
different ports:

- tracker → `https://origin.example.org:9000`
- origin node → `https://origin.example.org:8443`

TLS is terminated by **Caddy** (automatic Let's Encrypt); the GenomeHub
processes run plaintext on localhost behind it.

---

## 0. Accounts / DNS (done once)

- Oracle Cloud Always-Free VM (Ampere A1, Ubuntu 22.04): https://www.oracle.com/cloud/free/
- DuckDNS hostname `origin.example.org`: https://www.duckdns.org/
  → set it to the VM's **public IP** (DuckDNS dashboard, or its update URL).

Open ingress for **80** (ACME/TLS issuance), **8443** (node), **9000**
(tracker) in **both** places on Oracle:

1. VCN → Security List → add ingress rules (0.0.0.0/0, TCP 80, 8443, 9000).
2. On the VM, Oracle's Ubuntu image ships restrictive iptables — open them too:

```bash
sudo iptables -I INPUT -p tcp --dport 80   -j ACCEPT
sudo iptables -I INPUT -p tcp --dport 8443 -j ACCEPT
sudo iptables -I INPUT -p tcp --dport 9000 -j ACCEPT
sudo netfilter-persistent save
```

---

## 1. Install the binary

```bash
curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh
genomehub version
```

## 2. Keys

```bash
sudo mkdir -p /etc/genomehub && sudo chmod 700 /etc/genomehub
sudo genomehub keygen --out /etc/genomehub/origin  # origin.key = signs manifests (SECRET); origin.pub = share with users
sudo genomehub keygen --out /etc/genomehub/node    # node.key   = this node's network identity
(umask 077 && openssl rand -hex 32 | sudo tee /etc/genomehub/token.txt >/dev/null)  # control-plane auth token (SECRET)
sudo chmod 600 /etc/genomehub/origin.key /etc/genomehub/node.key /etc/genomehub/token.txt
```

## 3. Ingest genomes

```bash
sudo mkdir -p /var/lib/genomehub/{store,catalog}
genomehub import --fasta soybean.fa --organism "Glycine max" --assembly MySoy \
  --store /var/lib/genomehub/store --output /var/lib/genomehub/catalog/MySoy.manifest.json
# repeat per genome; optionally `genomehub delta`/`reindex` first for dedup savings
```

## 4. Caddy (TLS front)

Install Caddy (https://caddyserver.com/docs/install), then `/etc/caddy/Caddyfile`:

```
origin.example.org:8443 {
	reverse_proxy localhost:8080
}
origin.example.org:9000 {
	reverse_proxy localhost:9001
}
```

```bash
sudo systemctl restart caddy   # obtains a Let's Encrypt cert via :80 automatically
```

## 5. systemd units

`/etc/systemd/system/genomehub-tracker.service`:

```ini
[Unit]
Description=GenomeHub tracker
After=network.target

[Service]
ExecStart=/usr/local/bin/genomehub tracker --addr 127.0.0.1:9001 --require-identity --verify-announce
Restart=always
User=genomehub

[Install]
WantedBy=multi-user.target
```

`/etc/systemd/system/genomehub-node.service`:

```ini
[Unit]
Description=GenomeHub origin seeder
After=network.target genomehub-tracker.service

[Service]
EnvironmentFile=/etc/genomehub/node.env
ExecStart=/usr/local/bin/genomehub node \
  --tracker https://origin.example.org:9000 \
  --addr 127.0.0.1:8080 \
  --advertise https://origin.example.org:8443 \
  --catalog /var/lib/genomehub/catalog \
  --store /var/lib/genomehub/store \
  --identity /etc/genomehub/node.key \
  --sign-key /etc/genomehub/origin.key
Restart=always
User=genomehub

[Install]
WantedBy=multi-user.target
```

`/etc/genomehub/node.env`:

```
GENOMEHUB_TOKEN=<contents of /etc/genomehub/token.txt>
```

```bash
sudo useradd -r -s /usr/sbin/nologin genomehub
sudo chown -R genomehub: /var/lib/genomehub /etc/genomehub
sudo systemctl daemon-reload
sudo systemctl enable --now genomehub-tracker genomehub-node
sudo systemctl status genomehub-node --no-pager
```

---

## 6. Verify from your laptop

```bash
# tracker reachable
curl https://origin.example.org:9000/healthz          # -> ok
# node serving + signed
curl https://origin.example.org:8443/genomes/MySoy/manifest.sig -o /dev/null -w '%{http_code}\n'  # 200

# full download, peer-first, signature-verified (origin.pub = contents of /etc/genomehub/origin.pub)
genomehub download \
  --tracker https://origin.example.org:9000 \
  --server  https://origin.example.org:8443 \
  --assembly MySoy --output MySoy.fa \
  --verify-key <paste origin.pub hex>
genomehub verify --original soybean.fa --reconstructed MySoy.fa
```

## 7. Share with users

Publish two things:

- tracker + origin URLs above
- the **origin public key** (`origin.pub`) for `--verify-key`

Users download exactly as in step 6.

## 8. Add more seeders (the actual swarm)

On any other public, reachable host (partner lab, second VM):

```bash
genomehub keygen --out thisnode
# pull the genomes once (caches manifests + segments locally)
genomehub download --tracker https://origin.example.org:9000 \
  --server https://origin.example.org:8443 --assembly MySoy --output /dev/null \
  --store /var/lib/genomehub/store --verify-key <origin.pub>
# then reseed
genomehub node --tracker https://origin.example.org:9000 \
  --advertise https://that-host:8443 --catalog /var/lib/genomehub/catalog \
  --store /var/lib/genomehub/store --identity thisnode.key
```

---

## Turnkey lab stack (Docker Compose)

For a lab or a local trial, `deploy/docker-compose.yml` runs the tracker
(`:9000`), a node (`:8080`), the coordinator (`:9100`), Prometheus (`:9090`) and
Grafana (`:3000`):

```bash
docker compose -f deploy/docker-compose.yml up --build
```

Grafana opens at http://localhost:3000 (login `admin` / `admin` unless `GRAFANA_USER` and `GRAFANA_PASSWORD` are set) with the
GenomeHub Operations dashboard already provisioned.

## Notes & caveats

- **Reachability is required to seed.** A seeder must have a public IP + open
  port. Hosts behind NAT can download but won't serve outside peers — there is
  no hole-punching. Real swarms rely on a handful of public institutional
  seeders; everyone else benefits.
- **The origin must stay up.** Peers are caches; if all peers leave, only the
  origin still has the data. Keep at least one always-on seeder with the full
  catalog.
- **Updating genomes:** push new genomes to a running origin with `genomehub publish`
  (sets segments + installs & signs the manifest live without restarting), or stop
  the node before importing directly into its store/catalog.
- **Cost:** Oracle Always-Free covers the VM + 10 TB/mo egress at $0; peer
  offload keeps origin egress low. Effectively free at this scale.
- **Alternative (no VM at all):** if you don't need live P2P, `genomehub mirror`
  + free-egress object storage (R2/B2) hosts the same content statically — see
  the Near-zero-cost hosting section in the README.
