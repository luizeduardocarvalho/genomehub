package cmd

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/spf13/cobra"
)

var vaultRekeyVault string

var vaultRekeyCmd = &cobra.Command{
	Use:   "rekey",
	Short: "Re-encrypt all vault datasets under a fresh key epoch and purge prior epoch keys",
	Long: `Re-encrypts every dataset and segment inside an isolated Lab Vault under a
brand-new K_vault (KeyEpoch+1), deletes old ciphertext blobs and opaque
manifests, compacts the vault store, and removes all historical prior_keys
from vault.json.

Use this after 'vault remove-member' when NDA policy requires retiring previous
key epochs completely so old ciphertext cannot be correlated or decrypted with
older keys. Admin role required.

Example:
  genomehub vault rekey --vault antarctic-moss-2026`,
	RunE: runVaultRekey,
}

func init() {
	vaultRekeyCmd.Flags().StringVar(&vaultRekeyVault, "vault", "", "vault ID to rekey (required)")
	vaultRekeyCmd.MarkFlagRequired("vault")
	vaultCmd.AddCommand(vaultRekeyCmd)
}

func runVaultRekey(_ *cobra.Command, _ []string) error {
	vDir, err := vaultDir(vaultRekeyVault)
	if err != nil {
		return err
	}
	admin, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	rosterPath := filepath.Join(vDir, "vault.json")
	r, err := vault.LoadRoster(rosterPath)
	if err != nil {
		return err
	}
	oldKeys, err := r.UnwrapVaultKeysOrdered(admin)
	if err != nil {
		return err
	}

	// Verify admin role and decrypt ALL existing manifests BEFORE mutating disk.
	mDir := filepath.Join(vDir, "manifests")
	mFiles, err := filepath.Glob(filepath.Join(mDir, "*.manifest.enc"))
	if err != nil {
		return err
	}
	sort.Strings(mFiles)

	type loadedManifest struct {
		oldPath string
		vm      *vault.VaultManifest
	}
	loaded := make([]loadedManifest, 0, len(mFiles))
	oldSegHashes := map[string]struct{}{}
	for _, mf := range mFiles {
		raw, err := os.ReadFile(mf)
		if err != nil {
			return fmt.Errorf("read manifest %s: %w", filepath.Base(mf), err)
		}
		vm, _, err := vault.OpenManifestAnyKey(oldKeys, raw)
		if err != nil {
			return fmt.Errorf("cannot decrypt %s before rekey (aborting without changes): %w", filepath.Base(mf), err)
		}
		loaded = append(loaded, loadedManifest{oldPath: mf, vm: vm})
		for _, st := range vm.Streams {
			for _, seg := range st.Segments {
				oldSegHashes[strings.TrimPrefix(seg.Hash, "blake3:")] = struct{}{}
			}
		}
	}

	// Rotate roster key and purge prior_keys in memory (also checks admin role).
	newKey, err := r.RotateAndPurgePriorKeys(admin)
	if err != nil {
		return err
	}

	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return fmt.Errorf("open vault store: %w", err)
	}
	defer vs.Close()

	// Re-encrypt every unique segment once under newKey (preserving intra-vault dedup!).
	rekeyedSegs := map[string]vault.VaultSegment{}
	newSegHashes := map[string]struct{}{}
	newManifestPaths := map[string]struct{}{}

	for _, item := range loaded {
		vm := item.vm
		for si := range vm.Streams {
			for j := range vm.Streams[si].Segments {
				oldSeg := vm.Streams[si].Segments[j]
				oldHash := strings.TrimPrefix(oldSeg.Hash, "blake3:")
				if cached, ok := rekeyedSegs[oldHash]; ok {
					vm.Streams[si].Segments[j] = cached
					continue
				}

				oldBlob, err := vs.Get(oldHash)
				if err != nil {
					return fmt.Errorf("read segment %s during rekey: %w", oldHash, err)
				}
				if store.HashBytes(oldBlob) != oldHash {
					return fmt.Errorf("segment %s integrity check failed during rekey", oldHash)
				}
				oldSegKey, err := oldSeg.DecodeKey()
				if err != nil {
					return err
				}
				plain, err := vault.OpenSegment(oldBlob, oldSegKey)
				if err != nil {
					return fmt.Errorf("decrypt segment %s during rekey: %w", oldHash, err)
				}

				newBlob, newHash, newSegKey, err := vault.SealSegment(newKey, plain)
				if err != nil {
					return err
				}
				if _, err := vs.Put(newBlob); err != nil {
					return fmt.Errorf("store rekeyed segment %s: %w", newHash, err)
				}
				newSeg := vault.VaultSegment{
					Hash:      "blake3:" + newHash,
					Key:       base64.StdEncoding.EncodeToString(newSegKey[:]),
					PlainLen:  len(plain),
					CipherLen: len(newBlob),
				}
				rekeyedSegs[oldHash] = newSeg
				newSegHashes[newHash] = struct{}{}
				vm.Streams[si].Segments[j] = newSeg
			}
		}

		vm.KeyEpoch = r.KeyEpoch
		sealedM, err := vault.SealManifest(newKey, vm)
		if err != nil {
			return err
		}
		newOpaqueID := vault.OpaqueManifestID(newKey, vm.Assembly)
		newPath := filepath.Join(mDir, newOpaqueID+".manifest.enc")
		if err := os.WriteFile(newPath, sealedM, 0o600); err != nil {
			return err
		}
		newManifestPaths[newPath] = struct{}{}
	}

	// Commit rotated roster (with PriorKeys purged) before removing old blobs.
	if err := vault.SaveRoster(rosterPath, r); err != nil {
		return err
	}

	// Remove obsolete opaque manifests and old ciphertext blobs.
	for _, item := range loaded {
		if _, keep := newManifestPaths[item.oldPath]; !keep {
			_ = os.Remove(item.oldPath)
		}
	}
	purgedSegs := 0
	for h := range oldSegHashes {
		if _, keep := newSegHashes[h]; !keep {
			if err := vs.Delete(h); err == nil {
				purgedSegs++
			}
		}
	}
	_, _ = vs.GC(0.5)

	appendVaultAudit(vDir, "rekey", admin.Public().SignPub[:12],
		fmt.Sprintf("epoch=%d datasets=%d reencrypted=%d purged=%d", r.KeyEpoch, len(loaded), len(rekeyedSegs), purgedSegs))
	fmt.Printf("rekeyed vault %s → key epoch %d (purged all prior epoch keys)\n", r.VaultID, r.KeyEpoch)
	fmt.Printf("  datasets re-encrypted: %d (%d unique segment(s))\n", len(loaded), len(rekeyedSegs))
	fmt.Printf("  old segments purged:   %d\n", purgedSegs)
	return nil
}
