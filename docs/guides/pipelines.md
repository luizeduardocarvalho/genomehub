---
title: Use it in pipelines
summary: Replace curl/wget reference downloads in Snakemake and Nextflow with verified, cached fetches, including single loci.
order: 3
---

# Use it in pipelines

Pipelines usually start with `wget https://.../genome.fa.gz`: unverified, and
downloaded again for every project. With genomehub every reference is
signature-checked, pieces are cached once in a shared store, and a step can
fetch just the locus it needs.

Ready-made modules live in [`integrations/`](../../integrations/). Point them
at a shared folder so the whole lab or cluster reuses one cache:

```text
/shared/genomehub/segments   <- one store for everyone
```

Several jobs can use the same store at the same time: genomehub lets them take
turns ("waiting for the genome store ...") instead of failing. Set
`GENOMEHUB_STORE_WAIT=30m` if your jobs need longer than the default 10 minutes.

## Snakemake

The starter [`Snakefile`](../../integrations/snakemake/Snakefile) has two rules:

- `genomehub_download`: a whole genome (or chosen chromosomes) plus its `.fai` index
- `genomehub_region`: named loci, fetched without downloading the rest

Configure it in [`config.yaml`](../../integrations/snakemake/config.yaml):

```yaml
store: /shared/genomehub/segments
assemblies:
  - R64-1-1
regions:
  R64-1-1:
    chrVI_window: "VI:50001-60000"
```

Run it from the repository root:

```bash
snakemake -s integrations/snakemake/Snakefile \
  --configfile integrations/snakemake/config.yaml --cores 4
```

```text
genomes/R64-1-1.fa
genomes/R64-1-1.fa.fai
regions/R64-1-1/chrVI_window.fa
```

A second run does nothing, and a different project pointing at the same store
downloads nothing it already has.

## Nextflow

[`genomehub.nf`](../../integrations/nextflow/genomehub.nf) provides three DSL2
processes: `GENOMEHUB_DOWNLOAD`, `GENOMEHUB_REGION` and `GENOMEHUB_BLAST`.
Include them in your pipeline:

```groovy
include { GENOMEHUB_DOWNLOAD; GENOMEHUB_REGION } from './integrations/nextflow/genomehub.nf'
```

or try the starter workflow:

```bash
nextflow run integrations/nextflow/main.nf \
  --assemblies R64-1-1,ASM584v2 \
  --genomehub_store /shared/genomehub/segments
```

Every process reads these pipeline parameters; an empty value leaves the CLI
default in place:

| Parameter | Empty means |
| --- | --- |
| `genomehub_store` | Use `~/.genomehub/segments` (the starter workflow's default) |
| `genomehub_server` | The public mirror, or the server in `~/.genomehub/config.json` |
| `genomehub_tracker` | The public tracker (`none` disables peer-to-peer) |
| `genomehub_verify_key` | genomehub's built-in signing key |

`GENOMEHUB_DOWNLOAD` takes an optional comma-separated chromosome list (empty
for all) and a flag to also fetch the published GFF3/GTF annotation.
`GENOMEHUB_REGION` takes a 1-based inclusive interval such as `VI:50001-60000`.
`GENOMEHUB_BLAST` needs NCBI `blastn` on `PATH` next to genomehub, so it declares
no container; give it a list of assemblies and an optional cache cap such as
`10GB`.

The download and region processes declare the `ghcr.io/luizeduardocarvalho/genomehub:latest`
container. With Docker or Apptainer, bind-mount the shared store into it, e.g.
`singularity.runOptions = '-B /shared/genomehub'`.

## Any other workflow

It is one command, so it fits Make, Slurm scripts, CWL or WDL as well:

```bash
genomehub --store /shared/genomehub/segments download R64-1-1 --output ref.fa --fai
```

Pin the publisher's key in shared configs so a misconfigured mirror can never
feed your pipeline a different genome: `--verify-key <key>` (the public
network's keys are built in and used by default).
