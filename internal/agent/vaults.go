//go:build agent

package agent

import (
	"os"

	"github.com/luizeduardocarvalho/genomehub/internal/seqref"
)

var ErrVaultNotConfigured = seqref.ErrVaultNotConfigured

type (
	VaultConfig       = seqref.VaultConfig
	VaultRegistryFile = seqref.VaultRegistryFile
	VaultRegistry     = seqref.VaultRegistry
)

func NewVaultRegistry(path string) *VaultRegistry {
	return seqref.NewVaultRegistry(path)
}

func DefaultVaultRegistryPath() string {
	return seqref.DefaultVaultRegistryPath()
}

func writeJSONAtomic(path string, v any, mode os.FileMode) error {
	return seqref.WriteJSONAtomic(path, v, mode)
}
