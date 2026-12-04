---
title: Getting started
summary: Install genomehub, find a genome, download it, and see what you have. Five minutes, no account.
order: 1
---

# Getting started

GenomeHub gives you reference genomes the way Git gives you code: every file is
split into content-addressed pieces, signed by the publisher, and checked on
arrival. You download only pieces you don't already have, and a tampered or
corrupted piece is rejected before it reaches your disk.

No account or token is needed to download.

## Install

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.sh | sh
```

Homebrew:

```bash
brew install --cask luizeduardocarvalho/tap/genomehub
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/luizeduardocarvalho/genomehub/main/install.ps1 | iex
```

Check it worked:

```bash
genomehub version
```

## Find a genome

Browse the catalog in your browser at [genomehub.netlify.app/genomes](https://genomehub.netlify.app/genomes),
or search from the terminal. The search matches the assembly name, organism and
accession:

```bash
genomehub search Saccharomyces
```

```text
ASSEMBLY  ACCESSION        ORGANISM                   KIND      SEGMENTS  SIZE     VER
R64-1-1   GCF_000146045.2  Saccharomyces cerevisiae   manifest  22        11.6 MB  v1
ASM294v2  -                Schizosaccharomyces pombe  manifest  17        12.0 MB  v1
```

`genomehub search` with no query lists everything. The **ASSEMBLY** column is the
name you download by.

## Download it

```bash
genomehub download R64-1-1
```

```text
manifest R64-1-1 signature verified (key 96ce13dea10c…)
downloaded R64-1-1 → R64-1-1.fa
  segments: 22 fetched, 0 already local
```

That wrote `R64-1-1.fa` in the current folder. Along the way genomehub:

1. fetched the genome's manifest (the list of its pieces) and checked the
   publisher's signature,
2. fetched each piece from peers that have it, or from the public mirror,
3. re-hashed every piece and refused any that didn't match,
4. kept the pieces in a local cache (`~/.genomehub/segments`), so the next
   download of this genome, or of a related one that shares pieces, is mostly
   instant.

Want only part of it? One chromosome, a region, a BED file or a compressed
file: see [Download recipes](download-recipes.md).

## See what you have

```bash
genomehub info
```

shows how many pieces are cached and the disk they use. To free space:

```bash
genomehub gc --help
```

## When something goes wrong

The errors say what to do. Two you may meet:

- **Unknown chromosome name.** Names come from the assembly itself (yeast uses
  `I` … `XVI` and `Mito`, not `chr1`). The error lists the valid names, and so
  does each genome's page on the website.
- **A signature error.** Usually an outdated genomehub after the publisher
  rotated its key: run `genomehub version` and update (`genomehub update`, or
  `brew upgrade genomehub`). genomehub also tells you when a newer release is
  out.

## Next

- [Download recipes](download-recipes.md): chromosomes, regions, BED, gzip, piping into tools
- [Use it in pipelines](pipelines.md): Snakemake and Nextflow
- [Share genomes](seeding.md): help others download faster
- [Lab vaults](lab-vaults.md): keep unpublished data encrypted and shareable
