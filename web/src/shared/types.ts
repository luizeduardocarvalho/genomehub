/** Mirrors manifest.Lineage in internal/manifest/manifest.go. */
export interface Lineage {
  domain?: string;
  kingdom?: string;
  phylum?: string;
  class?: string;
  order?: string;
  family?: string;
  genus?: string;
  species?: string;
}

export const LINEAGE_RANKS = ['domain', 'kingdom', 'phylum', 'class', 'order', 'family', 'genus', 'species'] as const;
export type Rank = (typeof LINEAGE_RANKS)[number];

/** Mirrors httpapi.RegistryEntry: one row of registry.json. */
export interface RegistryEntry {
  assembly: string;
  organism?: string;
  accession?: string;
  taxonomy_id?: number;
  source?: string;
  license?: string;
  annotation_url?: string;
  assembly_level?: string;
  lineage?: Lineage;
  version: number;
  segments: number;
  bases: number;
  chromosomes?: number;
  created_at?: string;
  signed?: boolean;
  kind: 'manifest' | 'delta';
}

export interface SequenceSummary {
  name: string;
  length: number;
  segments: number;
}

/** Mirrors httpapi.GenomeSummary: genomes/{assembly}/summary.json. */
export interface GenomeSummary extends RegistryEntry {
  notes?: string;
  segments_root?: string;
  chunking?: { algorithm: string; min_size: number; max_size: number };
  sequences: SequenceSummary[];
}

/** Mirrors tracker.NodeView: one row of the tracker's GET /nodes. */
export interface NodeView {
  node_id: string;
  address: string;
  kind?: string;
  held: number;
  age_seconds: number;
  online: boolean;
}

/** The subset of a node's GET /status the network view shows. */
export interface NodeStatus {
  uptime_seconds: number;
  segments_held: number;
  manifests: string[] | null;
  requests: number;
  bytes_served: number;
  req_per_sec: number;
  bytes_per_sec: number;
  seeding: { assembly: string; organism?: string; have: number; total: number }[] | null;
}

/** Mirrors the mirror's client.json (cmd.ClientCompat): the oldest CLI release that works. */
export interface ClientCompat {
  minVersion: string;
  message?: string;
}
