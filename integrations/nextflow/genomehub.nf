process GENOMEHUB_DOWNLOAD {
    tag "${assembly}"
    container 'ghcr.io/luizeduardocarvalho/genomehub:latest'

    input:
    val assembly
    val chroms
    val with_annotation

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
    val region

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

    input:
    path query
    val assemblies
    val cache_max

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
