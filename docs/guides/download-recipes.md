---
title: Download recipes
summary: Whole genomes, single chromosomes, regions, BED files, gzip and BGZF, and piping straight into samtools, BLAST or minimap2.
order: 2
---

# Download recipes

Every recipe below uses yeast (`R64-1-1`) and was run against the public
network. Swap in any assembly from `genomehub search` or the
[catalog](https://genomehub.netlify.app/genomes). Each genome's page on the
website also builds these commands for you.

Only the pieces that overlap what you ask for are downloaded, so a region of a
large genome costs a few megabytes, not the whole assembly.

## Whole genome

```bash
genomehub download R64-1-1                          # writes R64-1-1.fa
genomehub download R64-1-1 --output yeast.fa        # choose the file name
```

## Some chromosomes

Use the names as they appear in the assembly. They are listed on the genome's
page, and a wrong name gets an error listing the valid ones.

```bash
genomehub download R64-1-1 --chrom I,II --output yeast-I-II.fa
genomehub download R64-1-1 --chrom Mito --output yeast-mito.fa
```

## Regions

Coordinates are 1-based and inclusive, like samtools: `name:start-end`. Repeat
`--region` for several; they come out in one FASTA, in order.

```bash
genomehub download R64-1-1 --region I:1-120 --output - 
genomehub download R64-1-1 --region I:1-60 --region Mito:1-60 --output loci.fa
```

```text
>I:1-120
CCACACCACACCCACACACCCACACACCACACCACACACCACACCACACCCACACACACA
CATCCTAACACTACCCTAACACAGCCCTAATCTAACCCTGGCCAACCTGTCTCTCAACTT
```

## A BED file

BED intervals are 0-based and half-open, as in the BED format. The fourth
column, when present, becomes the FASTA header:

```bash
printf "I\t0\t60\tstart_of_I\nXVI\t100\t160\tpiece_of_XVI\n" > loci.bed
genomehub download R64-1-1 --bed loci.bed --output loci.fa
```

```text
>start_of_I
...
>piece_of_XVI
...
```

## Compressed output

The output name picks the format:

| Name ends in | You get |
| --- | --- |
| `.fa` | plain FASTA |
| `.fa.gz` | gzip |
| `.fa.bgz` | BGZF (block gzip), which samtools can index and query |

Add `--fai` to also write a samtools index (`.fai`, plus `.gzi` for BGZF):

```bash
genomehub download R64-1-1 --chrom I,II --output yeast.fa.bgz --fai
samtools faidx yeast.fa.bgz II:1000-2000
```

## Straight into another tool

`--output -` writes FASTA to standard output. Pipe it into tools that read
standard input, or hand it to tools that want a file name with `<(...)`
(bash/zsh process substitution), so no intermediate FASTA is written:

```bash
genomehub download R64-1-1 --output - | bgzip > yeast.fa.gz
genomehub download R64-1-1 --chrom Mito --output - | grep -c '^>'
blastn -query gene.fa -subject <(genomehub download R64-1-1 --output -) -outfmt 6
minimap2 -ax map-ont <(genomehub download R64-1-1 --chrom IV --output -) reads.fastq.gz > aln.sam
```

Progress messages go to standard error, so they never mix into the FASTA.
For BLAST against many genomes at once, `genomehub blast` streams them for you
(see `genomehub blast --help`).

## Annotations

When a genome has a paired GFF3/GTF annotation (shown on its page), fetch it
with the sequence:

```bash
genomehub download <assembly> --with-annotation
```

## Settings you may want

| Flag | What it does |
| --- | --- |
| `--store DIR` | Where pieces are cached (default `~/.genomehub/segments`). Point a lab or cluster at one shared folder and nothing is downloaded twice. |
| `--parallel N` | How many pieces to fetch at once (default 8). |
| `--tracker none` | Skip peers and read only from the mirror. |
| `--server URL` | Use another mirror, e.g. your institution's ([Run your own mirror](own-mirror.md)). |

Save settings so you don't repeat them:

```bash
genomehub config set server https://data.example.org
genomehub config defaults      # what is in effect
```

Several genomehub commands can share one store: if one is already using it,
the next waits its turn instead of failing.
