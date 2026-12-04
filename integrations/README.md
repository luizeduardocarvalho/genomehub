# Bioinformatics Pipeline Integrations (Nextflow & Snakemake)

Drop-in starter modules for replacing unverified `curl`/`wget` FTP downloads in
bioinformatics workflows with pinned, Ed25519 + BLAKE3 verified **GenomeHub**
fetches backed by a shared deduplicated cluster `--store`.

## Why use GenomeHub inside pipelines?

- **Zero-trust verification**: Every manifest is Ed25519-verified and every
  segment is BLAKE3-hashed before your downstream aligner or variant caller
  reads a single base.
- **Shared cluster deduplication**: Point `--store` at a shared lab/cluster
  directory (e.g. `/shared/genomehub/segments`). Related assemblies, updated
  builds, and haplotypes only fetch the segments that actually changed.
- **Interval-only fetches (`--region` / `--bed`)**: Pull a single locus
  directly into a workflow step without transferring the entire genome.
- **Zero-disk streaming (`--output -`)**: Pipe verified FASTA straight into
  `minimap2`, `bwa-mem2`, `samtools`, or `blastn` when disk quotas are tight.

## Nextflow (DSL2)

Files:
- [`nextflow/genomehub.nf`](nextflow/genomehub.nf) - reusable `GENOMEHUB_DOWNLOAD`, `GENOMEHUB_REGION`, and `GENOMEHUB_BLAST` processes.
- [`nextflow/main.nf`](nextflow/main.nf) - starter workflow showing how to include and run them.

Quickstart:

```bash
nextflow run integrations/nextflow/main.nf \
  --assemblies R64-1-1,ASM584v2 \
  --genomehub_store /shared/genomehub/segments
```

Include in your own Nextflow pipeline:

```groovy
include { GENOMEHUB_DOWNLOAD; GENOMEHUB_REGION } from './integrations/nextflow/genomehub.nf'
```

> **HPC / Apptainer note:** `GENOMEHUB_DOWNLOAD` declares
> `container 'ghcr.io/luizeduardocarvalho/genomehub:latest'`. When using a
> shared `--store`, ensure that host directory is bind-mounted into the
> container (e.g. `singularity.runOptions = '-B /shared/genomehub'`).

## Snakemake

Files:
- [`snakemake/Snakefile`](snakemake/Snakefile) - reusable `genomehub_download` and `genomehub_region` rules.
- [`snakemake/config.yaml`](snakemake/config.yaml) - starter config for shared `--store`, assemblies, chromosomes, annotations, and locus extractions.

Quickstart (run from the repository root; jobs sharing one `--store` take turns
automatically):

```bash
snakemake -s integrations/snakemake/Snakefile \
  --configfile integrations/snakemake/config.yaml \
  --cores 4
```

`genomehub_region` writes `regions/{assembly}/{region_name}.fa`, one folder per
assembly. A flat `{assembly}_{region_name}.fa` cannot be split back into its
wildcards, because `_` appears in both assembly and region names.

## Streaming directly into tools (no intermediate FASTA)

Inside any shell block (Nextflow, Snakemake, or Slurm):

```bash
minimap2 -ax map-ont <(genomehub download R64-1-1 --chrom IV --output -) reads.fastq.gz
```
