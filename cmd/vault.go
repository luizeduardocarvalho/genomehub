package cmd

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/chunker"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/index"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/spf13/cobra"
	"github.com/zeebo/blake3"
)

var (
	vaultIdentityPath   string
	vaultPassphraseFile string

	vaultKeygenName string
	vaultKeygenOut  string

	vaultInitLab  string
	vaultInitMode string

	vaultMemberVault   string
	vaultMemberPubFile string
	vaultMemberSignPub string
	vaultMemberRole    string

	vaultImportVault     string
	vaultImportInput     string
	vaultImportFormat    string
	vaultImportAssembly  string
	vaultImportOrganism  string
	vaultImportEmbargo   string
	vaultImportNotes     string
	vaultImportStripQual bool

	vaultListID string

	vaultExtractVault    string
	vaultExtractAssembly string
	vaultExtractOutput   string

	vaultSealToPub  string
	vaultSealInput  string
	vaultSealOut    string
	vaultSealFormat string
	vaultSealNotes  string

	vaultUnsealVault    string
	vaultUnsealIn       string
	vaultUnsealAssembly string
	vaultUnsealOrganism string
	vaultUnsealEmbargo  string

	vaultPubVault           string
	vaultPubAssembly        string
	vaultPubCatalog         string
	vaultPubSignKey         string
	vaultPubOverrideEmbargo bool
	vaultPubConfirmPublic   string
)

var vaultCmd = &cobra.Command{
	Use:   "vault",
	Short: "Manage hard-isolated, end-to-end encrypted Lab Vaults (ADR 0005)",
	Long: `Labs & Encrypted Vaults keep unpublished genomes and raw sequencing runs
(FASTA, FASTQ, or generic blobs) strictly isolated from the public store under
~/.genomehub/vaults/<vault-id>/ (mode 0700).

All chunks are 4 KB-padded and encrypted with keyed convergent AES-256-GCM so
same-vault genomes still deduplicate while remaining completely opaque to
outsiders. Public 'node'/'seed' processes never open vault directories.`,
}

var vaultKeygenCmd = &cobra.Command{
	Use:   "keygen",
	Short: "Generate a researcher Ed25519 + X25519 identity keypair",
	RunE:  runVaultKeygen,
}

var vaultInitCmd = &cobra.Command{
	Use:   "init <vault-id>",
	Short: "Initialize a new encrypted Lab Vault (defaults to private mode)",
	Args:  cobra.ExactArgs(1),
	RunE:  runVaultInit,
}

var vaultAddMemberCmd = &cobra.Command{
	Use:   "add-member",
	Short: "Grant a lab member or peer reviewer access to a vault",
	RunE:  runVaultAddMember,
}

var vaultRemoveMemberCmd = &cobra.Command{
	Use:   "remove-member",
	Short: "Revoke a member and rotate the vault master key (KeyEpoch+1)",
	RunE:  runVaultRemoveMember,
}

var vaultImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Encrypt and import a FASTA, FASTQ, or binary file into an isolated vault",
	RunE:  runVaultImport,
}

var vaultListCmd = &cobra.Command{
	Use:   "list",
	Short: "List local vaults or decrypt and list datasets inside a vault",
	RunE:  runVaultList,
}

var vaultExtractCmd = &cobra.Command{
	Use:     "extract",
	Aliases: []string{"export", "get"},
	Short:   "Decrypt and extract a dataset from a local vault (supports --output - for FASTA)",
	RunE:    runVaultExtract,
}

var vaultSealCmd = &cobra.Command{
	Use:   "seal",
	Short: "Write-only sequencing vendor drop-box: seal a file to a lab's public key",
	RunE:  runVaultSeal,
}

var vaultUnsealCmd = &cobra.Command{
	Use:   "unseal",
	Short: "Decrypt a vendor .ghseal package and import it directly into a vault",
	RunE:  runVaultUnseal,
}

var vaultPublishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Unseal an embargo-cleared FASTA from a vault into the public store and catalog",
	RunE:  runVaultPublish,
}

func init() {
	vaultCmd.PersistentFlags().StringVar(&vaultIdentityPath, "identity", "", "researcher private identity file (default: ~/.genomehub/researcher.key)")
	vaultCmd.PersistentFlags().StringVar(&vaultPassphraseFile, "passphrase-file", "", "file containing passphrase to encrypt/unlock researcher.key (or set GENOMEHUB_VAULT_PASSPHRASE)")

	vaultKeygenCmd.Flags().StringVar(&vaultKeygenName, "name", "", "human-readable researcher or lab name")
	vaultKeygenCmd.Flags().StringVar(&vaultKeygenOut, "out", "", "private key output path (default: ~/.genomehub/researcher.key; writes sibling .pub)")

	vaultInitCmd.Flags().StringVar(&vaultInitLab, "lab", "", "lab or consortium name")
	vaultInitCmd.Flags().StringVar(&vaultInitMode, "mode", vault.ModePrivate, "vault access mode: private (default, member-authenticated) or relay (opt-in zero-knowledge caching)")

	vaultAddMemberCmd.Flags().StringVar(&vaultMemberVault, "vault", "", "vault ID (required)")
	vaultAddMemberCmd.Flags().StringVar(&vaultMemberPubFile, "pubkey", "", "path to member's researcher.pub file (required)")
	vaultAddMemberCmd.Flags().StringVar(&vaultMemberRole, "role", vault.RoleMember, "member role: admin, member, or reviewer")
	vaultAddMemberCmd.MarkFlagRequired("vault")
	vaultAddMemberCmd.MarkFlagRequired("pubkey")

	vaultRemoveMemberCmd.Flags().StringVar(&vaultMemberVault, "vault", "", "vault ID (required)")
	vaultRemoveMemberCmd.Flags().StringVar(&vaultMemberSignPub, "sign-pub", "", "member Ed25519 sign_pub hex to remove")
	vaultRemoveMemberCmd.Flags().StringVar(&vaultMemberPubFile, "pubkey", "", "path to member's researcher.pub file to remove")
	vaultRemoveMemberCmd.MarkFlagRequired("vault")

	vaultImportCmd.Flags().StringVar(&vaultImportVault, "vault", "", "vault ID (required)")
	vaultImportCmd.Flags().StringVar(&vaultImportInput, "input", "", "input FASTA, FASTQ, or binary file (required)")
	vaultImportCmd.Flags().StringVar(&vaultImportFormat, "format", "auto", "dataset format: auto, fasta, fastq, or blob")
	vaultImportCmd.Flags().StringVar(&vaultImportAssembly, "assembly", "", "dataset/assembly name (default: filename stem)")
	vaultImportCmd.Flags().StringVar(&vaultImportOrganism, "organism", "", "organism name (stored encrypted inside manifest)")
	vaultImportCmd.Flags().StringVar(&vaultImportEmbargo, "embargo-until", "", "optional embargo date (YYYY-MM-DD or RFC3339) enforced by vault publish")
	vaultImportCmd.Flags().StringVar(&vaultImportNotes, "notes", "", "optional encrypted notes")
	vaultImportCmd.Flags().BoolVar(&vaultImportStripQual, "strip-qual", false, "strip FASTQ quality scores into BLAST-ready FASTA before encrypting (smaller store; fastq inputs only)")
	vaultImportCmd.MarkFlagRequired("vault")
	vaultImportCmd.MarkFlagRequired("input")

	vaultListCmd.Flags().StringVar(&vaultListID, "vault", "", "vault ID to unlock and inspect (omit to list all local vaults)")

	vaultExtractCmd.Flags().StringVar(&vaultExtractVault, "vault", "", "vault ID (required)")
	vaultExtractCmd.Flags().StringVar(&vaultExtractAssembly, "assembly", "", "dataset/assembly name to extract (required)")
	vaultExtractCmd.Flags().StringVar(&vaultExtractOutput, "output", "", "output file path (required; '-' streams FASTA to stdout)")
	vaultExtractCmd.MarkFlagRequired("vault")
	vaultExtractCmd.MarkFlagRequired("assembly")
	vaultExtractCmd.MarkFlagRequired("output")

	vaultSealCmd.Flags().StringVar(&vaultSealToPub, "to-pubkey", "", "recipient lab's researcher.pub file (required)")
	vaultSealCmd.Flags().StringVar(&vaultSealInput, "input", "", "input FASTA, FASTQ, or file to seal (required)")
	vaultSealCmd.Flags().StringVar(&vaultSealOut, "out", "", "output .ghseal archive path (default: <input>.ghseal)")
	vaultSealCmd.Flags().StringVar(&vaultSealFormat, "format", "auto", "dataset format: auto, fasta, fastq, or blob")
	vaultSealCmd.Flags().StringVar(&vaultSealNotes, "notes", "", "optional delivery notes (e.g. sequencing run ID)")
	vaultSealCmd.MarkFlagRequired("to-pubkey")
	vaultSealCmd.MarkFlagRequired("input")

	vaultUnsealCmd.Flags().StringVar(&vaultUnsealVault, "vault", "", "target vault ID (required)")
	vaultUnsealCmd.Flags().StringVar(&vaultUnsealIn, "in", "", "input .ghseal archive path (required)")
	vaultUnsealCmd.Flags().StringVar(&vaultUnsealAssembly, "assembly", "", "dataset/assembly name override")
	vaultUnsealCmd.Flags().StringVar(&vaultUnsealOrganism, "organism", "", "organism name")
	vaultUnsealCmd.Flags().StringVar(&vaultUnsealEmbargo, "embargo-until", "", "embargo date (YYYY-MM-DD or RFC3339)")
	vaultUnsealCmd.MarkFlagRequired("vault")
	vaultUnsealCmd.MarkFlagRequired("in")

	vaultPublishCmd.Flags().StringVar(&vaultPubVault, "vault", "", "source vault ID (required)")
	vaultPublishCmd.Flags().StringVar(&vaultPubAssembly, "assembly", "", "FASTA assembly name to publish publicly (required)")
	vaultPublishCmd.Flags().StringVar(&vaultPubCatalog, "catalog", ".", "public catalog directory for <assembly>.manifest.json")
	vaultPublishCmd.Flags().StringVar(&vaultPubSignKey, "sign-key", "", "optional origin ed25519 private key to sign the public manifest")
	vaultPublishCmd.Flags().BoolVar(&vaultPubOverrideEmbargo, "override-embargo", false, "override an active embargo_until lock (requires --confirm-public)")
	vaultPublishCmd.Flags().StringVar(&vaultPubConfirmPublic, "confirm-public", "", "repeat the exact assembly name to confirm overriding an active embargo")
	vaultPublishCmd.MarkFlagRequired("vault")
	vaultPublishCmd.MarkFlagRequired("assembly")

	vaultCmd.AddCommand(
		vaultKeygenCmd,
		vaultInitCmd,
		vaultAddMemberCmd,
		vaultRemoveMemberCmd,
		vaultImportCmd,
		vaultListCmd,
		vaultExtractCmd,
		vaultSealCmd,
		vaultUnsealCmd,
		vaultPublishCmd,
	)
	rootCmd.AddCommand(vaultCmd)
}

func vaultsRootDir() string {
	return filepath.Join(filepath.Dir(storeDir), "vaults")
}

func vaultDir(vaultID string) (string, error) {
	if !vault.IsSafeVaultID(vaultID) {
		return "", fmt.Errorf("invalid vault id %q", vaultID)
	}
	return filepath.Join(vaultsRootDir(), vaultID), nil
}

func defaultResearcherKeyPath() string {
	if strings.TrimSpace(vaultIdentityPath) != "" {
		return vaultIdentityPath
	}
	return filepath.Join(filepath.Dir(storeDir), "researcher.key")
}

func resolveVaultPassphrase() (string, error) {
	if p := strings.TrimSpace(vaultPassphraseFile); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read --passphrase-file %s: %w", p, err)
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	return os.Getenv("GENOMEHUB_VAULT_PASSPHRASE"), nil
}

func loadVaultIdentityFrom(p string) (*vault.Identity, error) {
	pass, err := resolveVaultPassphrase()
	if err != nil {
		return nil, err
	}
	id, err := vault.LoadIdentityWithPassphrase(p, pass)
	if err != nil {
		if errors.Is(err, vault.ErrPassphraseRequired) {
			return nil, fmt.Errorf("identity %s is encrypted: set GENOMEHUB_VAULT_PASSPHRASE or pass --passphrase-file", p)
		}
		return nil, fmt.Errorf("load researcher identity %s (run `genomehub vault keygen` first): %w", p, err)
	}
	return id, nil
}

func loadVaultIdentity() (*vault.Identity, error) {
	return loadVaultIdentityFrom(defaultResearcherKeyPath())
}

func appendVaultAudit(vDir, op, actor, note string) {
	rec := map[string]any{
		"time":  time.Now().UTC().Format(time.RFC3339),
		"op":    op,
		"actor": actor,
		"note":  note,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	p := filepath.Join(vDir, "audit.jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func detectVaultFormat(path, flagFmt string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(flagFmt))
	if f != "" && f != "auto" {
		switch f {
		case vault.FormatFASTA, vault.FormatFASTQ, vault.FormatBlob:
			return f, nil
		default:
			return "", fmt.Errorf("invalid --format %q (expected auto, fasta, fastq, or blob)", flagFmt)
		}
	}
	low := strings.ToLower(filepath.Base(path))
	low = strings.TrimSuffix(low, ".gz")
	low = strings.TrimSuffix(low, ".bgz")
	switch {
	case strings.HasSuffix(low, ".fa") || strings.HasSuffix(low, ".fna") || strings.HasSuffix(low, ".fasta"):
		return vault.FormatFASTA, nil
	case strings.HasSuffix(low, ".fq") || strings.HasSuffix(low, ".fastq"):
		return vault.FormatFASTQ, nil
	default:
		return vault.FormatBlob, nil
	}
}

func parseEmbargoDate(raw string) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	return nil, fmt.Errorf("invalid --embargo-until %q (expected YYYY-MM-DD or RFC3339)", raw)
}

func runVaultKeygen(_ *cobra.Command, _ []string) error {
	privPath := vaultKeygenOut
	if strings.TrimSpace(privPath) == "" {
		privPath = defaultResearcherKeyPath()
	}
	pubPath := strings.TrimSuffix(privPath, ".key") + ".pub"
	if _, err := os.Stat(privPath); err == nil {
		return fmt.Errorf("identity already exists at %s (pass --out to write elsewhere)", privPath)
	}
	pass, err := resolveVaultPassphrase()
	if err != nil {
		return err
	}
	id, err := vault.GenerateIdentity(vaultKeygenName)
	if err != nil {
		return err
	}
	if err := vault.SaveIdentityWithPassphrase(privPath, pubPath, id, pass); err != nil {
		return err
	}
	pub := id.Public()
	fmt.Printf("generated researcher identity:\n")
	if pass != "" {
		fmt.Printf("  private:  %s (mode 0600, encrypted at rest with PBKDF2-SHA512 + AES-256-GCM)\n", privPath)
	} else {
		fmt.Printf("  private:  %s (mode 0600 — keep secret; set GENOMEHUB_VAULT_PASSPHRASE or --passphrase-file to encrypt at rest)\n", privPath)
	}
	fmt.Printf("  public:   %s (share with lab admins or sequencing vendors)\n", pubPath)
	fmt.Printf("  sign_pub: %s\n", pub.SignPub)
	fmt.Printf("  box_pub:  %s\n", pub.BoxPub)
	return nil
}

func runVaultInit(_ *cobra.Command, args []string) error {
	vaultID := strings.TrimSpace(args[0])
	vDir, err := vaultDir(vaultID)
	if err != nil {
		return err
	}
	rosterPath := filepath.Join(vDir, "vault.json")
	if _, err := os.Stat(rosterPath); err == nil {
		return fmt.Errorf("vault %q already exists at %s", vaultID, vDir)
	}
	admin, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, _, err := vault.InitRoster(vaultID, vaultInitLab, vaultInitMode, admin)
	if err != nil {
		return err
	}
	for _, sub := range []string{vDir, filepath.Join(vDir, "segments"), filepath.Join(vDir, "manifests")} {
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return err
		}
		_ = os.Chmod(sub, 0o700)
	}
	if err := vault.SaveRoster(rosterPath, r); err != nil {
		return err
	}
	appendVaultAudit(vDir, "init", admin.Public().SignPub[:12], "mode="+r.Mode)

	fmt.Printf("initialized vault %s\n", r.VaultID)
	fmt.Printf("  dir:   %s (mode 0700, isolated from public store)\n", vDir)
	fmt.Printf("  mode:  %s\n", r.Mode)
	fmt.Printf("  admin: %s\n", admin.Public().SignPub)
	if r.Mode == vault.ModeRelay {
		fmt.Fprintln(os.Stderr, "  note: relay mode allows untrusted relays/R2 to cache opaque encrypted blobs (IPs, sync timing, and coarse size are visible to relays; DNA and names remain encrypted)")
	}
	return nil
}

func runVaultAddMember(_ *cobra.Command, _ []string) error {
	vDir, err := vaultDir(vaultMemberVault)
	if err != nil {
		return err
	}
	admin, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	vKey, err := r.UnwrapVaultKey(admin)
	if err != nil {
		return err
	}
	memberPub, err := vault.LoadPublicIdentity(vaultMemberPubFile)
	if err != nil {
		return err
	}
	if err := r.AddMember(admin, vKey, memberPub, vaultMemberRole); err != nil {
		return err
	}
	if err := vault.SaveRoster(filepath.Join(vDir, "vault.json"), r); err != nil {
		return err
	}
	appendVaultAudit(vDir, "add-member", admin.Public().SignPub[:12], fmt.Sprintf("member=%s role=%s", memberPub.SignPub[:12], vaultMemberRole))
	fmt.Printf("added %s (%s) to vault %s as %s\n", memberPub.SignPub[:12], memberPub.Name, r.VaultID, vaultMemberRole)
	return nil
}

func runVaultRemoveMember(_ *cobra.Command, _ []string) error {
	vDir, err := vaultDir(vaultMemberVault)
	if err != nil {
		return err
	}
	admin, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	targetPub := strings.TrimSpace(vaultMemberSignPub)
	if targetPub == "" && strings.TrimSpace(vaultMemberPubFile) != "" {
		mp, err := vault.LoadPublicIdentity(vaultMemberPubFile)
		if err != nil {
			return err
		}
		targetPub = mp.SignPub
	}
	if targetPub == "" {
		return fmt.Errorf("specify --sign-pub or --pubkey of the member to remove")
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	if _, err := r.RemoveMemberAndRotate(admin, targetPub); err != nil {
		return err
	}
	if err := vault.SaveRoster(filepath.Join(vDir, "vault.json"), r); err != nil {
		return err
	}
	appendVaultAudit(vDir, "remove-member-rotate", admin.Public().SignPub[:12], fmt.Sprintf("removed=%s epoch=%d", targetPub[:min(12, len(targetPub))], r.KeyEpoch))
	fmt.Printf("removed member and rotated vault %s to key epoch %d (%d remaining member(s))\n", r.VaultID, r.KeyEpoch, len(r.Members))
	return nil
}

func runVaultImport(_ *cobra.Command, _ []string) error {
	return importFileIntoVaultWithOpts(vaultImportVault, vaultImportInput, vaultImportFormat, vaultImportAssembly, vaultImportOrganism, vaultImportEmbargo, vaultImportNotes, vaultImportStripQual)
}

func importFileIntoVault(vaultID, inputPath, formatFlag, assemblyFlag, organism, embargoStr, notes string) error {
	return importFileIntoVaultWithOpts(vaultID, inputPath, formatFlag, assemblyFlag, organism, embargoStr, notes, false)
}

func importFileIntoVaultWithOpts(vaultID, inputPath, formatFlag, assemblyFlag, organism, embargoStr, notes string, stripQual bool) error {
	format, err := detectVaultFormat(inputPath, formatFlag)
	if err != nil {
		return err
	}
	f, err := os.Open(inputPath)
	if err != nil {
		return err
	}
	defer f.Close()

	assembly := strings.TrimSpace(assemblyFlag)
	if assembly == "" {
		assembly = defaultAssemblyFromPath(inputPath)
	}
	return importReaderIntoVault(vaultID, f, filepath.Base(inputPath), format, assembly, organism, embargoStr, notes, stripQual)
}

func importReaderIntoVault(vaultID string, input io.Reader, streamName, format, assemblyFlag, organism, embargoStr, notes string, stripQual bool) error {
	vDir, err := vaultDir(vaultID)
	if err != nil {
		return err
	}
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	vKey, err := r.UnwrapVaultKey(id)
	if err != nil {
		return err
	}
	if stripQual && format != vault.FormatFASTQ {
		return fmt.Errorf("--strip-qual is only supported for FASTQ inputs (detected format %q)", format)
	}
	embargo, err := parseEmbargoDate(embargoStr)
	if err != nil {
		return err
	}
	assembly := sanitizeAssemblyName(strings.TrimSpace(assemblyFlag))
	if assembly == "" {
		return fmt.Errorf("could not derive dataset name; pass --assembly explicitly")
	}

	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return fmt.Errorf("open vault store: %w", err)
	}
	defer vs.Close()

	var streams []vault.VaultStream
	var totalPlain int64
	var totalCipher int64
	totalSegs := 0

	if format == vault.FormatFASTA {
		chroms, err := fasta.ReadFrom(input)
		if err != nil {
			return fmt.Errorf("read fasta: %w", err)
		}
		cfg := chunker.Config{MinSize: chunker.DefaultMinSize, MaxSize: chunker.DefaultMaxSize}
		for _, c := range chroms {
			chunks := chunker.Split(c.Sequence, cfg)
			var segs []vault.VaultSegment
			for _, ch := range chunks {
				blob, cHash, segKey, err := vault.SealSegment(vKey, ch)
				if err != nil {
					return err
				}
				storedHash, err := vs.Put(blob)
				if err != nil {
					return fmt.Errorf("store encrypted segment: %w", err)
				}
				if storedHash != cHash {
					return fmt.Errorf("vault store hash mismatch: %s != %s", storedHash, cHash)
				}
				segs = append(segs, vault.VaultSegment{
					Hash:      "blake3:" + cHash,
					Key:       base64.StdEncoding.EncodeToString(segKey[:]),
					PlainLen:  len(ch),
					CipherLen: len(blob),
				})
				totalCipher += int64(len(blob))
				totalSegs++
			}
			streams = append(streams, vault.VaultStream{
				Name:     c.Name,
				Length:   int64(len(c.Sequence)),
				Hash:     "blake3:" + store.HashBytes(c.Sequence),
				Segments: segs,
			})
			totalPlain += int64(len(c.Sequence))
		}
	} else {
		// Streaming chunked encryption for raw Nanopore/PacBio FASTQ or arbitrary blobs.
		var src io.Reader = input
		var stripErrCh chan error
		var stripStats vault.FASTQStripStats
		storedFormat := format
		if stripQual {
			storedFormat = vault.FormatFASTAReads
			pr, pw := io.Pipe()
			stripErrCh = make(chan error, 1)
			go func() {
				var serr error
				stripStats, serr = vault.StripFASTQQuality(input, pw)
				_ = pw.CloseWithError(serr)
				stripErrCh <- serr
			}()
			src = pr
		}

		const rawChunkSize = 64 * 1024
		buf := make([]byte, rawChunkSize)
		hPlain := blake3.New()
		var segs []vault.VaultSegment
		for {
			n, rerr := io.ReadFull(src, buf)
			if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
				return rerr
			}
			if n > 0 {
				chunk := buf[:n]
				_, _ = hPlain.Write(chunk)
				blob, cHash, segKey, err := vault.SealSegment(vKey, chunk)
				if err != nil {
					return err
				}
				if _, err := vs.Put(blob); err != nil {
					return fmt.Errorf("store encrypted chunk: %w", err)
				}
				segs = append(segs, vault.VaultSegment{
					Hash:      "blake3:" + cHash,
					Key:       base64.StdEncoding.EncodeToString(segKey[:]),
					PlainLen:  n,
					CipherLen: len(blob),
				})
				totalPlain += int64(n)
				totalCipher += int64(len(blob))
				totalSegs++
			}
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				break
			}
		}
		if stripErrCh != nil {
			if serr := <-stripErrCh; serr != nil {
				return fmt.Errorf("strip fastq quality scores: %w", serr)
			}
			format = storedFormat
			fmt.Fprintf(os.Stderr, "stripped FASTQ quality scores: %d read(s), %d bp → %s FASTA\n",
				stripStats.Reads, stripStats.Bases, fmtBytes(totalPlain))
		}
		if streamName == "" {
			streamName = assembly
		}
		streams = append(streams, vault.VaultStream{
			Name:     streamName,
			Length:   totalPlain,
			Hash:     "blake3:" + hex.EncodeToString(hPlain.Sum(nil)),
			Segments: segs,
		})
	}

	vm := &vault.VaultManifest{
		Version:      1,
		VaultID:      r.VaultID,
		KeyEpoch:     r.KeyEpoch,
		Assembly:     assembly,
		Format:       format,
		Organism:     organism,
		Notes:        notes,
		EmbargoUntil: embargo,
		TotalBytes:   totalPlain,
		CreatedAt:    time.Now().UTC().Truncate(time.Second),
		Streams:      streams,
	}
	sealedM, err := vault.SealManifest(vKey, vm)
	if err != nil {
		return err
	}
	opaqueID := vault.OpaqueManifestID(vKey, assembly)
	mDir := filepath.Join(vDir, "manifests")
	if err := os.MkdirAll(mDir, 0o700); err != nil {
		return err
	}
	mPath := filepath.Join(mDir, opaqueID+".manifest.enc")
	if err := os.WriteFile(mPath, sealedM, 0o600); err != nil {
		return err
	}
	appendVaultAudit(vDir, "import", id.Public().SignPub[:12], fmt.Sprintf("opaque=%s format=%s segs=%d", opaqueID, format, totalSegs))

	fmt.Printf("imported 🔒 %s into vault %s (%s, %s plaintext → %s encrypted across %d segments)\n",
		assembly, r.VaultID, format, fmtBytes(totalPlain), fmtBytes(totalCipher), totalSegs)
	fmt.Printf("  opaque manifest: %s\n", opaqueID+".manifest.enc")
	if embargo != nil {
		fmt.Printf("  embargo until:   %s\n", embargo.Format("2006-01-02"))
	}
	return nil
}

func runVaultList(_ *cobra.Command, _ []string) error {
	if strings.TrimSpace(vaultListID) == "" {
		entries, err := os.ReadDir(vaultsRootDir())
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Println("no local vaults (create one with `genomehub vault init <vault-id>`)")
				return nil
			}
			return err
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		if len(names) == 0 {
			fmt.Println("no local vaults")
			return nil
		}
		fmt.Printf("%-24s %-9s %5s %8s %9s\n", "VAULT", "MODE", "EPOCH", "MEMBERS", "DATASETS")
		for _, name := range names {
			vDir := filepath.Join(vaultsRootDir(), name)
			r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
			if err != nil {
				fmt.Printf("%-24s (invalid roster: %v)\n", name, err)
				continue
			}
			mFiles, _ := filepath.Glob(filepath.Join(vDir, "manifests", "*.manifest.enc"))
			fmt.Printf("%-24s %-9s %5d %8d %9d\n", r.VaultID, r.Mode, r.KeyEpoch, len(r.Members), len(mFiles))
		}
		return nil
	}

	vDir, err := vaultDir(vaultListID)
	if err != nil {
		return err
	}
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	keys, err := r.UnwrapVaultKeysOrdered(id)
	if err != nil {
		return err
	}

	mFiles, err := filepath.Glob(filepath.Join(vDir, "manifests", "*.manifest.enc"))
	if err != nil {
		return err
	}
	sort.Strings(mFiles)
	fmt.Printf("vault %s (mode=%s, epoch=%d, %d member(s)):\n\n", r.VaultID, r.Mode, r.KeyEpoch, len(r.Members))
	if len(mFiles) == 0 {
		fmt.Println("  (empty vault)")
		return nil
	}
	fmt.Printf("  %-22s %-6s %5s %10s  %-12s  %s\n", "DATASET", "FORMAT", "EPOCH", "SIZE", "EMBARGO", "OPAQUE ID")
	for _, mf := range mFiles {
		raw, err := os.ReadFile(mf)
		if err != nil {
			continue
		}
		vm, _, err := vault.OpenManifestAnyKey(keys, raw)
		if err != nil {
			fmt.Printf("  %-22s %-6s %5s %10s  %-12s  %s\n", "🔒 (locked/other epoch)", "?", "?", "?", "?", filepath.Base(mf))
			continue
		}
		emb := "none"
		if vm.EmbargoUntil != nil {
			emb = vm.EmbargoUntil.Format("2006-01-02")
		}
		fmt.Printf("  🔒 %-19s %-6s %5d %10s  %-12s  %s\n", vm.Assembly, vm.Format, vm.KeyEpoch, fmtBytes(vm.TotalBytes), emb, strings.TrimSuffix(filepath.Base(mf), ".manifest.enc"))
	}
	return nil
}

func loadVaultManifestByName(vDir string, keys [][32]byte, assembly string) (*vault.VaultManifest, error) {
	var lastErr error
	for _, k := range keys {
		opaqueID := vault.OpaqueManifestID(k, assembly)
		p := filepath.Join(vDir, "manifests", opaqueID+".manifest.enc")
		raw, err := os.ReadFile(p)
		if err != nil {
			lastErr = err
			continue
		}
		vm, err := vault.OpenManifest(k, raw)
		if err == nil {
			return vm, nil
		}
		lastErr = err
	}
	return nil, fmt.Errorf("dataset %q not found in vault: %w", assembly, lastErr)
}

func extractVaultFASTA(vDir string, vm *vault.VaultManifest) ([]fasta.Chromosome, error) {
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return nil, err
	}
	defer vs.Close()

	chroms := make([]fasta.Chromosome, 0, len(vm.Streams))
	for _, st := range vm.Streams {
		seq := make([]byte, 0, min(int(st.Length), 16<<20))
		for _, seg := range st.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			blob, err := vs.Get(hash)
			if err != nil {
				return nil, fmt.Errorf("encrypted segment %s missing: %w", hash, err)
			}
			if store.HashBytes(blob) != hash {
				return nil, fmt.Errorf("encrypted segment %s integrity check failed", hash)
			}
			segKey, err := seg.DecodeKey()
			if err != nil {
				return nil, err
			}
			plain, err := vault.OpenSegment(blob, segKey)
			if err != nil {
				return nil, fmt.Errorf("decrypt segment %s: %w", hash, err)
			}
			seq = append(seq, plain...)
		}
		if got := "blake3:" + store.HashBytes(seq); got != st.Hash {
			return nil, fmt.Errorf("stream %s integrity check failed", st.Name)
		}
		chroms = append(chroms, fasta.Chromosome{Name: st.Name, Sequence: seq})
	}
	return chroms, nil
}

func runVaultExtract(_ *cobra.Command, _ []string) error {
	vDir, err := vaultDir(vaultExtractVault)
	if err != nil {
		return err
	}
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	keys, err := r.UnwrapVaultKeysOrdered(id)
	if err != nil {
		return err
	}
	vm, err := loadVaultManifestByName(vDir, keys, vaultExtractAssembly)
	if err != nil {
		return err
	}

	if vm.Format == vault.FormatFASTA {
		chroms, err := extractVaultFASTA(vDir, vm)
		if err != nil {
			return err
		}
		if _, err := writeFASTAOutput(vaultExtractOutput, chroms, false); err != nil {
			return err
		}
		if !isStdoutPath(vaultExtractOutput) {
			_ = os.Chmod(vaultExtractOutput, 0o600)
		}
		fmt.Fprintf(statusOut(vaultExtractOutput), "extracted 🔒 %s (%d chromosomes) → %s\n", vm.Assembly, len(chroms), vaultExtractOutput)
		return nil
	}

	// Stream raw FASTQ/blob directly to output file (or stdout if '-').
	vs, err := store.Open(filepath.Join(vDir, "segments"))
	if err != nil {
		return err
	}
	defer vs.Close()

	var dst io.Writer
	var outFile *os.File
	if isStdoutPath(vaultExtractOutput) {
		dst = fastaStdout
	} else {
		if err := os.MkdirAll(filepath.Dir(vaultExtractOutput), 0o700); err != nil {
			return err
		}
		outFile, err = os.OpenFile(vaultExtractOutput, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			blob, err := vs.Get(hash)
			if err != nil {
				return fmt.Errorf("encrypted segment %s missing: %w", hash, err)
			}
			if store.HashBytes(blob) != hash {
				return fmt.Errorf("encrypted segment %s integrity check failed", hash)
			}
			segKey, err := seg.DecodeKey()
			if err != nil {
				return err
			}
			plain, err := vault.OpenSegment(blob, segKey)
			if err != nil {
				return fmt.Errorf("decrypt segment %s: %w", hash, err)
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
	fmt.Fprintf(statusOut(vaultExtractOutput), "extracted 🔒 %s (%s, %s) → %s\n", vm.Assembly, vm.Format, fmtBytes(vm.TotalBytes), vaultExtractOutput)
	return nil
}

func runVaultSeal(_ *cobra.Command, _ []string) error {
	pub, err := vault.LoadPublicIdentity(vaultSealToPub)
	if err != nil {
		return err
	}
	format, err := detectVaultFormat(vaultSealInput, vaultSealFormat)
	if err != nil {
		return err
	}
	outPath := strings.TrimSpace(vaultSealOut)
	if outPath == "" {
		outPath = vaultSealInput + ".ghseal"
	}
	if err := vault.SealFile(pub.BoxPub, vaultSealInput, outPath, format, vaultSealNotes); err != nil {
		return err
	}
	fi, _ := os.Stat(outPath)
	var sz int64
	if fi != nil {
		sz = fi.Size()
	}
	fmt.Printf("sealed %s (%s) → %s (%s)\n", vaultSealInput, format, outPath, fmtBytes(sz))
	fmt.Printf("  recipient: %s (%s)\n", pub.Name, pub.BoxPub[:12])
	return nil
}

func runVaultUnseal(_ *cobra.Command, _ []string) error {
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	// Stream decrypted chunks straight from .ghseal into the vault encryptor in
	// memory so zero plaintext ever touches /tmp.
	hdr, rc, err := vault.OpenSealedReader(id, vaultUnsealIn)
	if err != nil {
		return err
	}
	defer rc.Close()

	asm := strings.TrimSpace(vaultUnsealAssembly)
	if asm == "" && hdr.FileName != "" {
		asm = defaultAssemblyFromPath(hdr.FileName)
	}
	format := hdr.Format
	if format == "" {
		format = vault.FormatBlob
	}
	return importReaderIntoVault(vaultUnsealVault, rc, hdr.FileName, format, asm, vaultUnsealOrganism, vaultUnsealEmbargo, hdr.Notes, false)
}

func runVaultPublish(_ *cobra.Command, _ []string) error {
	vDir, err := vaultDir(vaultPubVault)
	if err != nil {
		return err
	}
	id, err := loadVaultIdentity()
	if err != nil {
		return err
	}
	r, err := vault.LoadRoster(filepath.Join(vDir, "vault.json"))
	if err != nil {
		return err
	}
	keys, err := r.UnwrapVaultKeysOrdered(id)
	if err != nil {
		return err
	}
	vm, err := loadVaultManifestByName(vDir, keys, vaultPubAssembly)
	if err != nil {
		return err
	}
	if vm.Format != vault.FormatFASTA {
		return fmt.Errorf("vault publish currently supports FASTA assemblies (got format %q)", vm.Format)
	}

	if embErr := vm.CheckEmbargo(time.Now().UTC()); embErr != nil {
		if !vaultPubOverrideEmbargo || vaultPubConfirmPublic != vm.Assembly {
			return embErr
		}
		// Require admin role when overriding an active embargo.
		isAdmin := false
		for _, m := range r.Members {
			if m.SignPub == id.Public().SignPub && m.Role == vault.RoleAdmin {
				isAdmin = true
				break
			}
		}
		if !isAdmin {
			return fmt.Errorf("only a vault admin may override an active embargo")
		}
	}

	chroms, err := extractVaultFASTA(vDir, vm)
	if err != nil {
		return err
	}

	// Write plaintext segments into the PUBLIC store + index + sketch.
	pubStore, err := store.Open(storeDir)
	if err != nil {
		return fmt.Errorf("open public store: %w", err)
	}
	defer pubStore.Close()
	pubIdx, err := index.Open(indexDir())
	if err != nil {
		return fmt.Errorf("open public index: %w", err)
	}
	defer pubIdx.Close()

	cfg := chunker.Config{MinSize: chunker.DefaultMinSize, MaxSize: chunker.DefaultMaxSize}
	var mChroms []manifest.Chromosome
	totalBases := 0
	for _, c := range chroms {
		chunks := chunker.Split(c.Sequence, cfg)
		var segs []manifest.Segment
		for _, ch := range chunks {
			h, err := pubStore.Put(ch)
			if err != nil {
				return err
			}
			segs = append(segs, manifest.Segment{Hash: "blake3:" + h, Length: len(ch)})
			if err := pubIdx.Put(h, len(ch), vm.Assembly); err != nil {
				return err
			}
		}
		mChroms = append(mChroms, manifest.Chromosome{
			Name:     c.Name,
			Length:   len(c.Sequence),
			Hash:     "blake3:" + store.HashBytes(c.Sequence),
			Segments: segs,
		})
		totalBases += len(c.Sequence)
	}

	pubM := &manifest.Manifest{
		Version:      1,
		GraphVersion: 1,
		Organism:     vm.Organism,
		Assembly:     vm.Assembly,
		Accession:    vm.Accession,
		TaxonomyID:   vm.TaxonomyID,
		Source:       vm.Source,
		Notes:        vm.Notes,
		TotalBases:   totalBases,
		Encoding:     "raw-ascii",
		Chunking:     manifest.Chunking{Algorithm: "gear", MinSize: cfg.MinSize, MaxSize: cfg.MaxSize},
		CreatedAt:    time.Now().UTC(),
		SegmentsRoot: manifest.ComputeSegmentsRoot(mChroms),
		Chromosomes:  mChroms,
	}
	if err := os.MkdirAll(vaultPubCatalog, 0o755); err != nil {
		return err
	}
	outManifest := filepath.Join(vaultPubCatalog, vm.Assembly+".manifest.json")
	if err := pubM.Write(outManifest); err != nil {
		return err
	}
	_ = persistSketch(vm.Assembly, chroms)

	if vaultPubSignKey != "" {
		signer, err := sign.LoadSigner(vaultPubSignKey)
		if err != nil {
			return fmt.Errorf("load sign key: %w", err)
		}
		raw, err := os.ReadFile(outManifest)
		if err != nil {
			return err
		}
		if err := os.WriteFile(outManifest+".sig", signer.Sign(raw), 0o644); err != nil {
			return err
		}
	}
	appendVaultAudit(vDir, "publish", id.Public().SignPub[:12], "assembly="+vm.Assembly)
	fmt.Printf("published %s from vault %s to public catalog %s (%d bp; vault key remains private)\n",
		vm.Assembly, r.VaultID, outManifest, totalBases)
	return nil
}
