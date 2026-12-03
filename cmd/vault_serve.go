package cmd

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/spf13/cobra"
	"github.com/zeebo/blake3"
)

var (
	vaultServeID      string
	vaultServeAddr    string
	vaultServeTLSCert string
	vaultServeTLSKey  string

	vaultPullServer   string
	vaultPullAssembly string
	vaultPullOutput   string
	vaultPullCacheMax string

	dashVaultServer   string
	dashVaultIdentity string
)

var vaultServeCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve an isolated vault over HTTP with Ed25519 member authentication",
	Long: `Runs a dedicated HTTP server strictly for one isolated Lab Vault
(~/.genomehub/vaults/<vault-id>/). Unlike 'node'/'seed', this command:
  - Defaults to localhost (127.0.0.1:8444) for VPN/Tailscale/LAN use.
  - Never announces to any public tracker and offers no --tunnel flag.
  - Enforces Ed25519 member signatures on every read in 'private' mode (default),
    reloading vault.json dynamically so member revocations take effect immediately.`,
	RunE: runVaultServe,
}

var vaultPullCmd = &cobra.Command{
	Use:   "pull",
	Short: "Authenticate, stream, decrypt, and verify a dataset from a remote vault server",
	Long: `Connects to a lab's 'genomehub vault serve' endpoint using your local
researcher identity, verifies the signed vault.json roster, unwraps K_vault,
decrypts the opaque manifest, and streams verified segments directly to a local
file (mode 0600) or stdout ('--output -') for zero-disk laptop BLAST piping.

Example:
  genomehub vault pull --server http://lab-nas:8444 --assembly Sanionia_01 --output - | blastn -query gene.fa -subject -`,
	RunE: runVaultPull,
}

func init() {
	vaultServeCmd.Flags().StringVar(&vaultServeID, "vault", "", "vault ID to serve (required)")
	vaultServeCmd.Flags().StringVar(&vaultServeAddr, "addr", "127.0.0.1:8444", "listen address (default localhost; bind to LAN/VPN IP when sharing across lab)")
	vaultServeCmd.Flags().StringVar(&vaultServeTLSCert, "tls-cert", "", "optional PEM certificate file for HTTPS")
	vaultServeCmd.Flags().StringVar(&vaultServeTLSKey, "tls-key", "", "optional PEM private key file for HTTPS")
	vaultServeCmd.MarkFlagRequired("vault")

	vaultPullCmd.Flags().StringVar(&vaultPullServer, "server", "", "vault server base URL, e.g. http://lab-nas:8444 (required)")
	vaultPullCmd.Flags().StringVar(&vaultPullAssembly, "assembly", "", "dataset/assembly name to pull (required)")
	vaultPullCmd.Flags().StringVar(&vaultPullOutput, "output", "", "output file path (required; '-' streams to stdout)")
	vaultPullCmd.Flags().StringVar(&vaultPullCacheMax, "cache-max", "", "optional bounded local cache cap for encrypted segments (e.g. 10GB)")
	vaultPullCmd.MarkFlagRequired("server")
	vaultPullCmd.MarkFlagRequired("assembly")
	vaultPullCmd.MarkFlagRequired("output")

	vaultCmd.AddCommand(vaultServeCmd, vaultPullCmd)

	dashCmd.Flags().StringVar(&dashVaultServer, "vault-server", "", "optional vault server URL to show 🔒 opaque or unlocked status in Overview")
	dashCmd.Flags().StringVar(&dashVaultIdentity, "vault-identity", "", "optional researcher.key path so dash unlocks --vault-server locally")
}

func runVaultServe(_ *cobra.Command, _ []string) error {
	if (vaultServeTLSCert == "") != (vaultServeTLSKey == "") {
		return fmt.Errorf("--tls-cert and --tls-key must be set together")
	}
	vDir, err := vaultDir(vaultServeID)
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return fmt.Errorf("open vault store: %w", err)
	}
	defer vs.Close()

	vsrv, err := vault.NewServer(vDir, vs)
	if err != nil {
		return err
	}

	httpSrv := &http.Server{
		Addr:              vaultServeAddr,
		Handler:           vsrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	authDesc := "Ed25519 member signatures REQUIRED on every read"
	if r.Mode == vault.ModeRelay {
		authDesc = "relay mode (opaque ciphertext readable by relays; DNA & names encrypted)"
	}
	fmt.Fprintf(os.Stderr, "vault %s serving on %s\n", r.VaultID, vaultServeAddr)
	fmt.Fprintf(os.Stderr, "  mode:  %s (%s)\n", r.Mode, authDesc)
	fmt.Fprintf(os.Stderr, "  store: %s (isolated 0700; never announced to public tracker)\n", vDir)

	if err := listenAndServe(httpSrv, vaultServeTLSCert, vaultServeTLSKey); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

var vaultHTTPClient = &http.Client{Timeout: 2 * time.Minute}

func vaultSignedGET(base, path string, id *vault.Identity) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	vault.SignRequest(req, id)
	resp, err := vaultHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func runVaultPull(_ *cobra.Command, _ []string) error {
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	base := strings.TrimRight(strings.TrimSpace(vaultPullServer), "/")
	if base == "" {
		return fmt.Errorf("--server is required")
	}

	rosterBytes, err := vaultSignedGET(base, "/vault.json", id)
	if err != nil {
		return fmt.Errorf("fetch vault roster: %w", err)
	}
	var r vault.Roster
	if err := json.Unmarshal(rosterBytes, &r); err != nil {
		return fmt.Errorf("parse vault roster: %w", err)
	}
	vKey, err := r.UnwrapVaultKey(id)
	if err != nil {
		return fmt.Errorf("unlock vault %q: %w", r.VaultID, err)
	}

	opaqueID := vault.OpaqueManifestID(vKey, vaultPullAssembly)
	encManifest, err := vaultSignedGET(base, "/manifests/"+opaqueID, id)
	if err != nil {
		return fmt.Errorf("fetch opaque manifest for %q: %w", vaultPullAssembly, err)
	}
	vm, err := vault.OpenManifest(vKey, encManifest)
	if err != nil {
		return fmt.Errorf("decrypt manifest for %q: %w", vaultPullAssembly, err)
	}

	// Optional bounded local encrypted cache (kept strictly isolated inside vaults/<id>/cache/).
	var cacheStore *store.Store
	if strings.TrimSpace(vaultPullCacheMax) != "" {
		vDir, err := vaultDir(r.VaultID)
		if err != nil {
			return err
		}
		cachePath := filepath.Join(vDir, "cache")
		if err := os.MkdirAll(cachePath, 0o700); err != nil {
			return err
		}
		cacheStore, err = store.Open(cachePath)
		if err != nil {
			return err
		}
		defer cacheStore.Close()
		if err := applyCacheLimit(cacheStore, vaultPullCacheMax); err != nil {
			return err
		}
	}

	var wireBytes int64
	fetchSeg := func(seg vault.VaultSegment) ([]byte, error) {
		hash := strings.TrimPrefix(seg.Hash, "blake3:")
		var blob []byte
		var err error
		if cacheStore != nil {
			blob, err = cacheStore.Get(hash)
		}
		if len(blob) == 0 || err != nil {
			blob, err = vaultSignedGET(base, "/segments/"+hash, id)
			if err != nil {
				return nil, err
			}
			wireBytes += int64(len(blob))
			if store.HashBytes(blob) != hash {
				return nil, fmt.Errorf("encrypted segment %s BLAKE3 mismatch", hash)
			}
			if cacheStore != nil {
				_, _ = cacheStore.Put(blob)
			}
		}
		segKey, err := seg.DecodeKey()
		if err != nil {
			return nil, err
		}
		return vault.OpenSegment(blob, segKey)
	}

	if vm.Format == vault.FormatFASTA {
		chroms := make([]fasta.Chromosome, 0, len(vm.Streams))
		for _, st := range vm.Streams {
			seq := make([]byte, 0, min(int(st.Length), 16<<20))
			for _, seg := range st.Segments {
				plain, err := fetchSeg(seg)
				if err != nil {
					return err
				}
				seq = append(seq, plain...)
			}
			if got := "blake3:" + store.HashBytes(seq); got != st.Hash {
				return fmt.Errorf("stream %s integrity check failed", st.Name)
			}
			chroms = append(chroms, fasta.Chromosome{Name: st.Name, Sequence: seq})
		}
		if _, err := writeFASTAOutput(vaultPullOutput, chroms, false); err != nil {
			return err
		}
		if !isStdoutPath(vaultPullOutput) {
			_ = os.Chmod(vaultPullOutput, 0o600)
		}
		fmt.Fprintf(statusOut(vaultPullOutput), "pulled 🔒 %s from %s (%d chromosomes, %s over the wire) → %s\n",
			vm.Assembly, r.VaultID, len(chroms), fmtBytes(wireBytes), vaultPullOutput)
		return nil
	}

	// Stream decrypted FASTQ / generic blob directly to file (0600) or stdout ('-').
	var dst io.Writer
	var outFile *os.File
	if isStdoutPath(vaultPullOutput) {
		dst = fastaStdout
	} else {
		if err := os.MkdirAll(filepath.Dir(vaultPullOutput), 0o700); err != nil {
			return err
		}
		outFile, err = os.OpenFile(vaultPullOutput, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer outFile.Close()
		dst = outFile
	}
	bw := bufio.NewWriterSize(dst, 256*1024)
	for _, st := range vm.Streams {
		hPlain := blake3.New()
		for _, seg := range st.Segments {
			plain, err := fetchSeg(seg)
			if err != nil {
				return err
			}
			_, _ = hPlain.Write(plain)
			if _, err := bw.Write(plain); err != nil {
				return err
			}
		}
		if got := "blake3:" + hex.EncodeToString(hPlain.Sum(nil)); got != st.Hash {
			return fmt.Errorf("stream %s integrity check failed", st.Name)
		}
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if outFile != nil {
		if err := outFile.Close(); err != nil {
			return err
		}
	}
	fmt.Fprintf(statusOut(vaultPullOutput), "pulled 🔒 %s from %s (%s, %s over the wire) → %s\n",
		vm.Assembly, r.VaultID, vm.Format, fmtBytes(wireBytes), vaultPullOutput)
	return nil
}

// formatVaultDashSummary formats a single-line status summary for `dash`:
// shows "🔒 opaque (...)" when id is nil or cannot unlock the vault, or
// "🔒 <vault_id> (unlocked: ...)" when id holds valid member access.
func formatVaultDashSummary(serverURL string, id *vault.Identity) string {
	base := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if base == "" {
		return ""
	}
	rawStatus, err := vaultSignedGET(base, "/status", id)
	if err != nil {
		return "🔒 vault unreachable"
	}
	var st vault.VaultStatus
	if err := json.Unmarshal(rawStatus, &st); err != nil {
		return "🔒 vault error"
	}
	opaqueLine := fmt.Sprintf("🔒 %s (%s · %d dataset(s) · %d seg · %s)",
		st.Label, st.Mode, st.OpaqueDatasets, st.EncryptedSegments, fmtBytes(st.EncryptedBytes))
	if id == nil {
		return opaqueLine
	}

	rosterBytes, err := vaultSignedGET(base, "/vault.json", id)
	if err != nil {
		return opaqueLine
	}
	var r vault.Roster
	if err := json.Unmarshal(rosterBytes, &r); err != nil {
		return opaqueLine
	}
	vKey, err := r.UnwrapVaultKey(id)
	if err != nil {
		return opaqueLine
	}
	listBytes, err := vaultSignedGET(base, "/manifests", id)
	if err != nil {
		return opaqueLine
	}
	var list struct {
		Manifests []string `json:"manifests"`
	}
	if err := json.Unmarshal(listBytes, &list); err != nil {
		return opaqueLine
	}
	var unlocked []string
	for _, oid := range list.Manifests {
		enc, err := vaultSignedGET(base, "/manifests/"+oid, id)
		if err != nil {
			continue
		}
		if vm, err := vault.OpenManifest(vKey, enc); err == nil {
			unlocked = append(unlocked, vm.Assembly)
		}
	}
	if len(unlocked) == 0 {
		return fmt.Sprintf("🔒 %s (%s · unlocked · empty)", r.VaultID, r.Mode)
	}
	return fmt.Sprintf("🔒 %s (%s · unlocked: %s)", r.VaultID, r.Mode, strings.Join(unlocked, ", "))
}
