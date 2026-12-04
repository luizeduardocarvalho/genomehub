// Reusable Nextflow DSL2 modules for fetching cryptographically verified,
// deduplicated reference genomes, genomic intervals, and running deduplicated
// BLAST via GenomeHub.
//
// Configure a shared cluster cache so every pipeline run reuses content-addressed
// segments instead of re-downloading duplicate DNA:
//   params.genomehub_store      = "${System.getenv('HOME')}/.genomehub/segments"
//   params.genomehub_server     = '' // empty = default public mirror or ~/.genomehub/config.json
//   params.genomehub_tracker    = '' // empty = default tracker ('none' to disable P2P)
//   params.genomehub_verify_key = '' // empty = default pinned key

process GENOMEHUB_DOWNLOAD {
    tag "${assembly}"
    container 'ghcr.io/luizeduardocarvalho/genomehub:latest'

    input:
    val assembly
    val chroms          // optional comma-separated list as named in the assembly, e.g. 'I,II' (empty = all)
    val with_annotation // boolean: also download paired GFF3/GTF annotation if published

    output:
    tuple val(assembly), path("${assembly}.fa"), path("${assembly}.fa.fai"), emit: fasta
    tuple val(assembly), path("${assembly}.gff*"), optional: true,            emit: annotation

    script:
    def storeFlag   = params.genomehub_store      ? "--store '${params.genomehub_store}'"           : ""
    def serverFlag  = params.genomehub_server     ? "--server '${params.genomehub_server}'"         : ""
    def trackerFlag = params.genomehub_tracker    ? "--tracker '${params.genomehub_tracker}'"       : ""
    def verifyFlag  = params.genomehub_verify_key ? "--verify-key '${params.genomehub_verify_key}'" : ""
    def chromFlag   = chroms                      ? "--chrom '${chroms}'"                           : ""
    def annFlag     = with_annotation             ? "--with-annotation"                             : ""
    """
    genomehub download '${assembly}' \
        --output '${assembly}.fa' \
        --fai \
        ${storeFlag} \
        ${serverFlag} \
        ${trackerFlag} \
        ${verifyFlag} \
        ${chromFlag} \
        ${annFlag}
    """
}

process GENOMEHUB_REGION {
    tag "${assembly}:${region}"
    container 'ghcr.io/luizeduardocarvalho/genomehub:latest'

    input:
    val assembly
    val region // 1-based inclusive interval, e.g. 'VI:50001-60000'

    output:
    tuple val(assembly), val(region), path("region.fa"), emit: fasta

    script:
    def storeFlag   = params.genomehub_store      ? "--store '${params.genomehub_store}'"           : ""
    def serverFlag  = params.genomehub_server     ? "--server '${params.genomehub_server}'"         : ""
    def trackerFlag = params.genomehub_tracker    ? "--tracker '${params.genomehub_tracker}'"       : ""
    def verifyFlag  = params.genomehub_verify_key ? "--verify-key '${params.genomehub_verify_key}'" : ""
    """
    genomehub download '${assembly}' \
        --region '${region}' \
        --output region.fa \
        ${storeFlag} \
        ${serverFlag} \
        ${trackerFlag} \
        ${verifyFlag}
    """
}

process GENOMEHUB_BLAST {
    tag "${query.simpleName}"
    // Requires both genomehub and NCBI blastn on PATH (or custom container image).

    input:
    path query
    val assemblies // list of assembly names, e.g. ['R64-1-1', 'ASM294v2']
    val cache_max  // optional bounded cache cap, e.g. '10GB'

    output:
    path "blast_hits.tsv", emit: hits

    script:
    def storeFlag   = params.genomehub_store      ? "--store '${params.genomehub_store}'"           : ""
    def serverFlag  = params.genomehub_server     ? "--server '${params.genomehub_server}'"         : ""
    def trackerFlag = params.genomehub_tracker    ? "--tracker '${params.genomehub_tracker}'"       : ""
    def verifyFlag  = params.genomehub_verify_key ? "--verify-key '${params.genomehub_verify_key}'" : ""
    def cacheFlag   = cache_max                   ? "--cache-max '${cache_max}'"                    : ""
    def asmArgs     = assemblies.collect { "'${it}'" }.join(' ')
    """
    genomehub blast \
        --query '${query}' \
        --mode auto \
        --out blast_hits.tsv \
        ${storeFlag} \
        ${serverFlag} \
        ${trackerFlag} \
        ${verifyFlag} \
        ${cacheFlag} \
        ${asmArgs}
    """
}
