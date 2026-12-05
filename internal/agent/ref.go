//go:build agent

package agent

import (
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
)

const (
	RefKindVault  = seqref.KindVault
	RefKindPublic = seqref.KindPublic
)

// Reference is an alias to seqref.Reference so CLI and agent share one parser
// and canonical plaintext dataset digest definition.
type Reference = seqref.Reference

func ParseReference(raw string) (Reference, error) {
	return seqref.Parse(raw)
}

func VaultDatasetDigest(vm *vault.VaultManifest) string {
	return seqref.VaultDatasetDigest(vm)
}

func PublicDatasetDigest(m *manifest.Manifest) string {
	return seqref.PublicDatasetDigest(m)
}
