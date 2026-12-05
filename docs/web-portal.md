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

## Landing page (`/`)

Everything the landing page shows about the network is live; nothing is a
mockup.

- **Hero terminal ("Live network").** Genome, base, sequence and signed counts
  and the three newest genomes come from `registry.json`; the "Serving from"
  rows report the mirror (registry reachable or not) and the peers announced
  to the tracker's `/nodes`. A failed registry fetch turns the status to
  `offline` without wiping data that already rendered; a failed tracker fetch
  says "tracker unreachable" rather than claiming zero peers. Both refresh
  every 30 seconds while the tab is visible.
- **Zero peers.** With no seeders online the page never advertises "0": the
  terminal says "none online yet" with a link to the install section, the
  network section swaps its counters for an invitation with a copyable
  `genomehub seed --tunnel`, and the swarm map draws the mirror on an empty
  orbit with one slot marked "your node?".
- **Swarm map** (`renderNetwork` in `src/landing/main.ts`). Drawn from
  `/nodes` and `registry.json`. The mirror sits in the centre with a full ring
  (it holds every genome). Online peers sit on an orbit, largest first,
  clockwise from the top; a peer's radius grows with the square root of the
  segments it announces, scaled against the catalog's total segment count
  (the sum of `segments` over manifests), and its ring shows that share of the
  catalog (`<1%` for tiny holders, capped at 100% since peers can hold
  duplicates). Offline peers are small hollow dots on an outer orbit. At most
  18 online and 8 offline nodes are drawn; the rest are summarised as "+N more
  online". Every node is a focusable `listitem` whose `aria-label` carries its
  host, state, segments, share and last-seen age; hovering, tapping or tabbing
  to a node shows the same text in the inspector line under the map. The map
  re-renders on every 30-second poll and keeps keyboard focus on the same
  node. Before the tracker answers it shows a "connecting" orbit so the
  section does not shift; an unreachable tracker says so, and an unreachable
  registry turns the mirror amber.
- **Freshness.** The genome section footer shows the newest `created_at` in
  the registry as an ISO date.
- **Search shortcut.** `/` anywhere on the landing (except while typing in a
  field, or with Ctrl, Cmd or Alt held) opens `/genomes#search`; the catalog
  focuses its search box when the URL carries `#search` and then drops the
  hash. The desktop nav shows a `search /` link with
  `aria-keyshortcuts="/"`, and the genome section footer says "press / to
  search" on devices with a fine pointer. The catalog itself also binds `/`.
- **Commands.** Every shell command sits in a `.cmdline` with a copy button.
  The button names the command for screen readers, shows "copied ✓" for 1.5
  seconds, and the result is announced through a shared `role="status"`
  region; when the clipboard is unavailable the command text is selected so it
  can be copied by hand. Command text is a focusable, horizontally scrollable
  `code` element so long commands can be read with the keyboard. The install
  block has macOS / Linux and Windows tabs (Windows is preselected for Windows
  user agents); both one-liners come from `INSTALL_CMD` and
  `INSTALL_CMD_WINDOWS` in `src/shared/config.ts`.
- **How it works** lists what a user actually runs: install, `genomehub
  download`, `genomehub seed`, then watching the node on `/network` or in
  `genomehub dash`.
- **Ticker.** Scrolls the catalog's assemblies at a constant 40px/s, pauses on
  hover or focus, and goes static (amber) when the catalog is unreachable.
- **Motion.** `prefers-reduced-motion` stops the ticker, caret blink and status
  pulses (the caret stays visible) and disables smooth scrolling.
- **Type and contrast.** No visible text is smaller than 11px, and text uses
  `--muted`, `--dim` or brighter (at least 4.5:1 on every landing surface);
  `--faint` and `--line-soft` are for borders and decoration only. The e2e
  suite fails on any visible text under 11px.
- **Fonts.** JetBrains Mono is self-hosted from `src/shared/fonts/` (latin
  subset, woff2 only: 400, 400 italic, 500 and 700, OFL licence alongside) and
  declared in `src/shared/tokens.css` with `font-display: swap`, so the landing
  and portal share it. The landing preloads 400 and 700, the portal 400. No
  third-party font hosts are used, and the CSP in `netlify.toml` allows fonts
  from `'self'` only.
- **No layout shift.** The hero's latest-genomes list and the featured grid
  render skeleton rows of the final size until the registry answers, the swarm
  map renders its connecting state at boot, and anchored sections have
  `scroll-margin-top` equal to the sticky nav height. An e2e test delays the
  registry and fails if cumulative layout shift reaches 0.02.
- **Mobile.** Below 900px the nav links collapse into a menu button
  (`aria-expanded`, closes on Escape, outside click, picking a link or tabbing
  out of the nav). While open, a scrim dims the page and the page does not
  scroll. Below 560px the swarm map switches to a taller layout so its labels
  stay legible.

### Quality gates

- **Accessibility.** `e2e/a11y.spec.ts` runs axe (`@axe-core/playwright`, all
  default rules) on the landing with no peers, with peers, and with the
  registry and tracker down, on desktop and Pixel 7, plus the open mobile
  menu. Any violation fails the suite.
- **Visual regression.** `e2e/visual.spec.ts` takes full-page screenshots of
  the same three states on both projects, with the time fixed, animations
  disabled and the synced clock and version masked. Baselines live in
  `e2e/visual.spec.ts-snapshots/`, one per platform: `-darwin` for local Macs
  and `-linux` for CI. After an intended visual change, update both:

  ```sh
  cd web
  npx playwright test e2e/visual.spec.ts --update-snapshots
  docker run --rm --platform linux/amd64 --ipc=host \
    -v "$PWD/..:/repo" -v genomehub-web-nm:/repo/web/node_modules -w /repo/web \
    mcr.microsoft.com/playwright:v1.65.2-noble \
    bash -c "git config --global --add safe.directory /repo && npm ci && npx playwright test e2e/visual.spec.ts --update-snapshots"
  ```

  The CI `web` job runs inside the same image (`.github/workflows/ci.yml`), so
  its browser and system fonts match the `-linux` baselines exactly. When
  bumping `@playwright/test`, bump the image tag in both places and regenerate
  the `-linux` baselines. Review the new PNGs before committing them.
- **Lighthouse.** Against `npx vite preview` with the mobile preset, the
  landing targets performance 95+, and accessibility, best practices and SEO
  100. (`vite preview` does not compress responses, so "enable text
  compression" for `registry.json` is expected locally; Netlify compresses.)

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

Some CLI parsing rules the builder has to respect:

- `--chrom` is a cobra string slice, which parses its value as one CSV record, so
  a sequence name containing a comma, quote or leading space is CSV-quoted.
- An assembly name starting with `-` would read as a flag however it is quoted,
  so it is passed as `--assembly <name>` instead of positionally.
- The CLI writes `<assembly>.fa` by default, so only other paths get `--output`,
  written as `--output=<path>` so a path starting with `-` cannot read as a flag.

## Implementation notes

- **Release version in the nav.** `vite.config.ts` reads the newest git tag at
  build time (falling back to `dev` outside a git checkout), so the site never
  drifts from the CLI it documents. That is why Netlify's build command fetches
  tags first and CI checks out with `fetch-depth: 0`.
- **Client-side routes.** `/genomes`, `/network` and `/docs` (and everything
  under them) are rewritten to `portal.html`, by Netlify in production and by the
  Vite dev server locally. Links to `/` are full page loads of the landing page.
- **Content Security Policy.** `connect-src` allows any `https:` origin because
  the network view reads each peer's `/status` directly, and peers are arbitrary
  hosts announced to the tracker. Everything else is `'self'` plus Google Fonts.
- **Caching.** Vite fingerprints everything under `/assets`, so Netlify serves it
  with a one-year `immutable` cache.
- **Fetching.** `registry.json` is fetched once per page load and shared by every
  route (a failed fetch is forgotten so a retry hits the network); `client.json`
  only changes on key rotations, so it is also fetched once. A genome's
  `summary.json` is optional (older mirrors do not publish one): a 404 just hides
  the sequence list, while the registry entry decides whether the genome exists.
  An older tracker encodes an empty node list as `null`, which decodes as no
  peers. Registry URLs are accepted only as absolute `http(s)` URLs, so data can
  never produce a `javascript:` link.
- **Catalog search.** The search box is local state so typing stays instant; the
  URL follows it with `replace` (not `push`) after a debounce so the back button
  is not flooded with keystrokes. Every URL update is built from the latest URL
  state and the latest typed text, so a pending debounce and a chip click cannot
  overwrite each other. The input only resyncs from the URL when the URL's query differs from the
  last one the page routed itself (back button, clear filters), so a debounced
  route that lands late can never overwrite newer typing. Columns with no data in any row are dropped instead of
  rendered as dashes.
- **Taxonomy chips** form a two-level tree: domains first, then, once one is
  picked, its kingdoms (or phyla where NCBI has no kingdom, as for most protists).
  A domain with a single subgroup does not expand.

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
