package seqref

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

type goldenValidRef struct {
	Raw        string    `json:"raw"`
	Parsed     Reference `json:"parsed"`
	Canonical  string    `json:"canonical"`
	DigestOnly string    `json:"digest_only"`
}

type goldenDigestVector struct {
	Name      string               `json:"name"`
	VaultID   string               `json:"vault_id"`
	Assembly  string               `json:"assembly"`
	Streams   []goldenStreamVector `json:"streams"`
	Digest    string               `json:"digest"`
	VaultRef  string               `json:"vault_ref"`
	DigestRef string               `json:"digest_only_ref"`
	PublicRef string               `json:"public_ref"`
}

type goldenStreamVector struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
	Hash   string `json:"hash"`
}

type goldenContract struct {
	ContractVersion int                  `json:"contract_version"`
	ValidRefs       []goldenValidRef     `json:"valid_refs"`
	InvalidRefs     []string             `json:"invalid_refs"`
	DigestVectors   []goldenDigestVector `json:"digest_vectors"`
	RunRecords      []RunRecord          `json:"run_records"`
}

func buildGoldenContract(t *testing.T) goldenContract {
	t.Helper()

	seq1 := []byte("AAAACCCCGGGGTTTTAAAACCCCGGGGTTTT")
	seq2 := []byte("TGCATGCATGCATGCATGCA")
	h1 := "blake3:" + store.HashBytes(seq1)
	h2 := "blake3:" + store.HashBytes(seq2)

	vm := &vault.VaultManifest{
		Version:  1,
		VaultID:  "antarctic-moss-2026",
		Assembly: "Sanionia_Run01",
		Format:   vault.FormatFASTA,
		Streams: []vault.VaultStream{
			{Name: "chr1", Length: int64(len(seq1)), Hash: h1},
			{Name: "chr2", Length: int64(len(seq2)), Hash: h2},
		},
	}
	pubM := &manifest.Manifest{
		Version:  1,
		Assembly: "Sanionia_Run01",
		Chromosomes: []manifest.Chromosome{
			{Name: "chr1", Length: len(seq1), Hash: h1},
			{Name: "chr2", Length: len(seq2), Hash: h2},
		},
	}
	dVault := VaultDatasetDigest(vm)
	dPublic := PublicDatasetDigest(pubM)
	if dVault != dPublic {
		t.Fatalf("vault digest %s != public digest %s", dVault, dPublic)
	}

	vaultNamed := ForVault(vm, false)
	vaultDigestOnly := ForVault(vm, true)
	publicRef := ForPublic(pubM)

	validInputs := []string{
		vaultNamed.String(),
		vaultDigestOnly.String(),
		publicRef.String(),
		"genomehub:vault/moss-2026/Bryum_v1@blake3:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	}
	var validRefs []goldenValidRef
	for _, raw := range validInputs {
		parsed, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", raw, err)
		}
		validRefs = append(validRefs, goldenValidRef{
			Raw:        raw,
			Parsed:     parsed,
			Canonical:  parsed.String(),
			DigestOnly: parsed.DigestOnly().String(),
		})
	}

	invalidRefs := []string{
		"",
		"https://example.org/genome",
		"genomehub:vault/moss-2026/Bryum_v1",
		"genomehub:vault/moss-2026/Bryum_v1@sha256:" + dVault,
		"genomehub:vault/moss-2026/Bryum_v1@blake3:not-hex",
		"genomehub:vault/moss-2026/Bryum_v1@blake3:deadbeef",
		"genomehub:vault/../escape/Bryum_v1@blake3:" + dVault,
		"genomehub:vault/moss-2026/bad/name@blake3:" + dVault,
		"genomehub:public/a/b@blake3:" + dVault,
		"genomehub:unknown/foo@blake3:" + dVault,
	}
	for _, bad := range invalidRefs {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("expected Parse(%q) to fail", bad)
		}
	}

	tStart := time.Date(2026, 12, 3, 14, 5, 0, 0, time.UTC)
	tEnd := time.Date(2026, 12, 3, 14, 7, 12, 0, time.UTC)

	records := []RunRecord{
		{
			Version: RunRecordVersion,
			ID:      "run_1764770700000_a1b2c3d4e5f6",
			Action:  "verify",
			Inputs: []RunInput{
				{Role: "subject", Ref: vaultNamed.String()},
			},
			Outputs:          []RunOutput{},
			Command:          "genomehub verify --ref " + vaultNamed.String(),
			GenomeHubVersion: "0.8.0-beta.1",
			StartedAt:        tStart,
			FinishedAt:       tStart.Add(2 * time.Second),
			ExitCode:         0,
		},
		{
			Version: RunRecordVersion,
			ID:      "run_1764770705000_b2c3d4e5f6a1",
			Action:  "region",
			Inputs: []RunInput{
				{Role: "subject", Ref: publicRef.String()},
			},
			Outputs: []RunOutput{
				{Name: "region.fa", Digest: "blake3:" + store.HashBytes([]byte(">chr1:5-16\nCCCCGGGGTTTT\n")), Bytes: 24},
			},
			Params:           map[string]string{"regions": "chr1:5-16"},
			Command:          "genomehub region --ref " + publicRef.String() + " --region chr1:5-16",
			GenomeHubVersion: "0.8.0-beta.1",
			StartedAt:        tStart,
			FinishedAt:       tStart.Add(1 * time.Second),
			ExitCode:         0,
		},
		{
			Version: RunRecordVersion,
			ID:      "run_1764770710000_c3d4e5f6a1b2",
			Action:  "blast",
			Inputs: []RunInput{
				{Role: "subject", Ref: vaultDigestOnly.String()},
				{Role: "query", Name: "cold_tolerance.fa", Digest: "blake3:" + store.HashBytes([]byte(">q\nCCCCGGGGTTTT\n"))},
			},
			Outputs: []RunOutput{
				{Name: "hits.tsv", Digest: "blake3:" + store.HashBytes([]byte("hit\n")), Bytes: 4},
			},
			Params:           map[string]string{"evalue": "1e-10"},
			Command:          "genomehub blast --ref " + vaultDigestOnly.String() + " --evalue 1e-10",
			GenomeHubVersion: "0.8.0-beta.1",
			StartedAt:        tStart,
			FinishedAt:       tEnd,
			ExitCode:         0,
		},
	}

	return goldenContract{
		ContractVersion: RunRecordVersion,
		ValidRefs:       validRefs,
		InvalidRefs:     invalidRefs,
		DigestVectors: []goldenDigestVector{
			{
				Name:     "two-chromosome-fasta",
				VaultID:  vm.VaultID,
				Assembly: vm.Assembly,
				Streams: []goldenStreamVector{
					{Name: "chr1", Length: int64(len(seq1)), Hash: h1},
					{Name: "chr2", Length: int64(len(seq2)), Hash: h2},
				},
				Digest:    dVault,
				VaultRef:  vaultNamed.String(),
				DigestRef: vaultDigestOnly.String(),
				PublicRef: publicRef.String(),
			},
		},
		RunRecords: records,
	}
}

func TestAgentContractGolden(t *testing.T) {
	want, err := json.MarshalIndent(buildGoldenContract(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')

	path := filepath.Join("..", "..", "sdk", "agent-client", "test", "golden.json")
	if os.Getenv("GOLDEN_UPDATE") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate with GOLDEN_UPDATE=1 go test ./internal/seqref -run TestAgentContractGolden)", path, err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s is out of date with internal/seqref; regenerate with GOLDEN_UPDATE=1 go test ./internal/seqref -run TestAgentContractGolden", path)
	}
}
