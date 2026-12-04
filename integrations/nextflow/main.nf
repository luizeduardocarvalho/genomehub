#!/usr/bin/env nextflow
nextflow.enable.dsl = 2

params.assemblies           = 'R64-1-1'
params.chroms               = ''
params.with_annotation      = false
params.genomehub_store      = "${System.getenv('HOME')}/.genomehub/segments"
params.genomehub_server     = ''
params.genomehub_tracker    = ''
params.genomehub_verify_key = ''

include { GENOMEHUB_DOWNLOAD } from './genomehub.nf'

workflow {
    assemblies_ch = Channel.fromList(params.assemblies.split(',').collect { it.trim() }.findAll { it })

    GENOMEHUB_DOWNLOAD(
        assemblies_ch,
        params.chroms,
        params.with_annotation,
    )

    GENOMEHUB_DOWNLOAD.out.fasta.view { asm, fa, fai ->
        "Fetched verified genome ${asm}: ${fa} (index: ${fai})"
    }
}
