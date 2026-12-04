# Web portal

The site in [`web/`](../web/) has two parts, built together by Vite and deployed to
Netlify ([`netlify.toml`](../netlify.toml)):

| Path | Page | What it is |
| --- | --- | --- |
| `/` | `index.html` + `src/landing/` | Static landing page with live stats and featured genomes |
| `/genomes` | `portal.html` + `src/portal/` | Catalog: search, taxonomy and assembly-level filters, sorting |
| `/genomes/<assembly>` | portal | Genome page: metadata, lineage, sequence list, download command builder |
| `/network` | portal | Live swarm view from the tracker, with per-peer status |

The portal is a small Preact app (TypeScript, `preact-iso` router). Shared code
(API decoding, search, the download command builder, formatting, design
tokens) lives in `web/src/shared/` and is used by both pages.

## Data it reads

Everything is static JSON written by `genomehub mirror` next to the segments it
uploads, so the portal needs no server of its own:

| File | Written by | Contents |
| --- | --- | --- |
| `registry.json` | `mirror` | One `httpapi.RegistryEntry` per genome: organism, accession, taxid, assembly level, lineage, sizes, `signed` |
| `genomes/<assembly>/summary.json` | `mirror` | `httpapi.GenomeSummary`: the registry entry plus every sequence's name, length and segment count (no segment hashes) |
| `client.json` | `mirror --min-client-version` | Oldest CLI release that works with the mirror, shown next to every download command (optional) |
| `<tracker>/nodes` | tracker | Peers announcing to the tracker |
| `<peer>/status` | node | A peer's uptime, throughput and per-genome coverage (HTTPS peers only; a secure page cannot fetch plain HTTP) |

A node serves the same documents at `/registry.json` and
`/genomes/<assembly>/summary.json`, so a node can stand in for the mirror.

The public `r2.dev` URL sends no CORS headers, so the browser reads catalog
files through a same-origin Netlify proxy at `/r2/...`. Only `registry.json`,
`client.json` and `summary.json` are proxied; segments never pass through Netlify. Once a
custom domain with CORS fronts the bucket ([custom-domain.md](custom-domain.md)),
build with `VITE_DATA_BASE=https://<domain>` and drop the proxy rules.

Every field is decoded defensively (`src/shared/api.ts`): wrong types are
dropped, not rendered, and all text goes through Preact/`textContent`, never
`innerHTML`.

## Docs (`/docs`)

The guides in [`docs/guides/`](guides/) are the site's `/docs` section. A Vite
plugin (`web/vite-docs-plugin.ts`) renders them with `marked` at build time
(`web/src/docs/render.ts`): front matter gives each guide's title, summary and
order, headings get anchors and an outline, links to other guides become
`/docs/<slug>` and links to repo files become GitHub URLs. The rendered guides
ship as a separate chunk loaded only on `/docs`. Their HTML is inserted with
`dangerouslySetInnerHTML`, which is safe only because it comes from this
repository at build time; never feed it network data.

Unit tests check every real guide (titles, cross-links, no example genomes
missing from the catalog); `e2e/docs.spec.ts` covers browsing on desktop and
phones. To add a guide, drop a Markdown file with front matter in
`docs/guides/`, run each of its commands for real, and it appears on the docs
home in `order`.

## Download commands

The genome page builds `genomehub download` commands that match the CLI's own
rules (`src/shared/command.ts`, mirrored from `cmd/download.go` and
`internal/fasta/region.go`):

- The public mirror, tracker and origin key are CLI defaults, so commands omit
  `--server`, `--tracker` and `--verify-key`.
- `--chrom` and `--region` are mutually exclusive; regions are 1-based,
  inclusive, and checked against the real sequence names and lengths.
- `--fai` needs `.fa` or `.bgz` output (not plain `.gz`, not stdout).
- For a genome whose manifest has no published signature, the plain command
  fails with "manifest is not signed". The page says so, and only adds
  `--no-verify` when the user explicitly ticks the box.

## Publishing catalog metadata (operator runbook)

The portal's taxonomy filters, lineage and sequence lists come from manifest
metadata. To backfill it for an existing catalog and publish:

```sh
# 0. No local catalog? Fetch the published manifests (small JSON files).
MIRROR=https://pub-0d606518eb99438ea971b92f0721f593.r2.dev
mkdir -p catalog
curl -fsS "$MIRROR/registry.json" | jq -r '.[] | select(.kind == "manifest") | .assembly' |
  while read -r a; do curl -fsS "$MIRROR/genomes/$a/manifest" -o "catalog/$a.manifest.json"; done

# 1. Fill accession, taxid, assembly level and lineage from NCBI Datasets.
#    Preview first; every match must be within 1% of the manifest's length.
genomehub enrich --catalog ./catalog --dry-run
genomehub enrich --catalog ./catalog --sign-key origin.key

# 2. Write the metadata tree: signed manifests, registry.json, summary.json.
#    --metadata-only skips segments, so no local store is needed when the
#    bucket already holds them (e.g. after scripts/seed-r2.sh).
genomehub mirror --catalog ./catalog --out ./meta --sign-key origin.key --metadata-only

# 3. Upload. Only the small JSON/manifest files change.
rclone copy ./meta r2:genomehub --progress
```

This also publishes a signature for every manifest, which fixes downloads of
genomes whose bucket has no `manifest.sig` yet (the CLI verifies by default).

`scripts/seed-r2.sh` runs step 2 for the whole bucket automatically at the end
of every seeding run.

`enrich` matches by accession when a manifest has one, otherwise by assembly
name. Curated names that NCBI does not index need a pin
(`--accession ASSEMBLY=GCF_...`). For the public catalog as of 2026-12-03,
these pins were verified against NCBI (length within 1%, organism checked):

```sh
genomehub enrich --catalog ./catalog --sign-key origin.key \
  --accession AdV-C=GCF_000858645.1 \
  --accession BDGP6=GCF_000001215.4 \
  --accession Chlamydomonas_v5.5=GCF_000002595.2 \
  --accession HIV-1=GCF_000864765.1 \
  --accession HSV-1=GCF_000859985.2 \
  --accession MS2=GCF_000847485.1 \
  --accession Pfalciparum3D7=GCF_000002765.6 \
  --accession Phypa_V5=GCF_000002425.5 \
  --accession R64-1-1=GCF_000146045.2 \
  --accession S.magellanicum_v1.1=GCA_021904315.1 \
  --accession SARS-CoV-2=GCF_009858895.2 \
  --accession T4=GCF_000836945.1 \
  --accession T7=GCF_000844825.1 \
  --accession TMV=GCF_000854365.1 \
  --accession lambda=GCF_000840245.1 \
  --accession phiX174=GCF_000819615.1
```

`ASM294v2` (*S. pombe*) and `Phypa_V3` are superseded assembly versions that
the NCBI Datasets API no longer serves, so they stay without NCBI metadata.
Do not pin them to the newer version: `Phypa_V3` passes the length check
against `Phypa V5`, but it is a different assembly.

## Development

```sh
cd web
npm ci
npm run dev        # http://localhost:5173, reads the live public catalog via /r2

# Against your own catalog instead: run a node and point the dev proxy at it.
genomehub serve --catalog ./catalog --addr 127.0.0.1:8099
GENOMEHUB_DATA_ORIGIN=http://127.0.0.1:8099 npm run dev

npm run typecheck  # app + tooling configs
npm test           # unit tests (Vitest, jsdom)
npx playwright test  # E2E on the production build, desktop + mobile, fixture data
```

E2E fixtures in `web/e2e/fixtures/` are real `registry.json` / `summary.json`
documents produced by `genomehub serve` from an enriched catalog. Every E2E
test also fails on uncaught page errors and on horizontal overflow.
