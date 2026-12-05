# GenomeHub guides

These guides are also published at
[genomehub.netlify.app/docs](https://genomehub.netlify.app/docs), built from
these files (see `web/src/docs/render.ts`).

1. [Getting started](getting-started.md): install, find a genome, download it
2. [Download recipes](download-recipes.md): chromosomes, regions, BED, gzip/BGZF, piping into tools
3. [Use it in pipelines](pipelines.md): Snakemake and Nextflow
4. [Share genomes (seeding)](seeding.md): seed from a laptop or server
5. [The terminal dashboard](terminal-dashboard.md): watch and control a seeder with `genomehub dash`
6. [Lab vaults](lab-vaults.md): encrypted storage, sequencing deliveries, sharing, revocation
7. [Run your own mirror](own-mirror.md): publish your institution's genomes
8. [Integrate with web apps (Beta)](web-integration.md): connect any ELN, LIMS, or portal to the local agent

## Writing a guide

- Front matter sets `title`, `summary` (shown on the docs home) and `order`.
- Link other guides as `other-guide.md` and repo files with relative paths; the
  site rewrites them to `/docs/...` and GitHub links.
- Run every command before it goes in. The guides promise that every command is
  real and works against the public network.
