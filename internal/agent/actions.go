//go:build agent

package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/vault"
	"github.com/zeebo/blake3"
)

const (
	maxRegionResponseBytes = 4 << 20 // 4 MiB cap on returned FASTA sequence in browser
	maxBlastQueryBytes     = 4 << 20 // 4 MiB cap on pasted/uploaded query FASTA
	maxBlastOutputBytes    = 8 << 20 // 8 MiB cap on returned BLAST TSV
)

var safeEvalueRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

var allowedBlastTasks = map[string]bool{
	"":             true,
	"megablast":    true,
	"dc-megablast": true,
	"blastn":       true,
	"blastn-short": true,
}

type ExecutorConfig struct {
	GenomeHubDir  string // default ~/.genomehub
	VaultRegistry *VaultRegistry
	KeyManager    *KeyManager
	HTTPClient    *http.Client
	PublicServer  string // optional public catalog base URL for genomehub:public/... refs
	DefaultCache  string // e.g. "10GB"
	BlastBin      string // default "blastn"
}

type sharedCache struct {
	store *store.Store
	refs  int
}

// Executor runs the closed set of typed v1 actions (status, verify, region, blast).
// It never evaluates shell strings.
type Executor struct {
	cfg ExecutorConfig

	cacheMu sync.Mutex
	caches  map[string]*sharedCache
}

func NewExecutor(cfg ExecutorConfig) *Executor {
	if cfg.GenomeHubDir == "" {
		home, _ := os.UserHomeDir()
		cfg.GenomeHubDir = filepath.Join(home, ".genomehub")
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 2 * time.Minute}
	}
	if strings.TrimSpace(cfg.BlastBin) == "" {
		cfg.BlastBin = "blastn"
	}
	return &Executor{
		cfg:    cfg,
		caches: map[string]*sharedCache{},
	}
}

// acquireCache opens (or shares) a bounded encrypted segment cache store at
// cachePath so concurrent agent jobs on the same vault do not fail on
// BadgerDB's exclusive directory lock. The returned release func closes the
// underlying store once the last active user finishes.
func (e *Executor) acquireCache(cachePath string, maxBytes int64) (*store.Store, func(), error) {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()

	if sc, ok := e.caches[cachePath]; ok {
		sc.refs++
		return sc.store, func() { e.releaseCache(cachePath) }, nil
	}
	if err := os.MkdirAll(cachePath, 0o700); err != nil {
		return nil, nil, err
	}
	cs, err := store.OpenWait(cachePath, 5*time.Second, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := cs.SetCacheLimit(maxBytes); err != nil {
		_ = cs.Close()
		return nil, nil, err
	}
	e.caches[cachePath] = &sharedCache{store: cs, refs: 1}
	return cs, func() { e.releaseCache(cachePath) }, nil
}

func (e *Executor) releaseCache(cachePath string) {
	e.cacheMu.Lock()
	sc, ok := e.caches[cachePath]
	if !ok {
		e.cacheMu.Unlock()
		return
	}
	sc.refs--
	var toClose *store.Store
	if sc.refs <= 0 {
		toClose = sc.store
		delete(e.caches, cachePath)
	}
	e.cacheMu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

type StatusParams struct {
	VaultID string `json:"vault_id,omitempty"`
}

type VerifyParams struct {
	Ref string `json:"ref"`
}

type RegionParams struct {
	Ref     string   `json:"ref"`
	Regions []string `json:"regions"`
}

type BlastParams struct {
	Refs       []string `json:"refs"`
	QueryName  string   `json:"query_name,omitempty"`
	QueryFASTA string   `json:"query_fasta"`
	Evalue     string   `json:"evalue,omitempty"`
	Task       string   `json:"task,omitempty"`
	Chroms     []string `json:"chroms,omitempty"`
	CacheMax   string   `json:"cache_max,omitempty"`
}

func (e *Executor) Run(ctx context.Context, spec JobSpec, emit *JobEmitter) (ActionOutcome, error) {
	switch spec.Action {
	case ActionStatus:
		var p StatusParams
		if len(spec.Params) > 0 {
			if err := json.Unmarshal(spec.Params, &p); err != nil {
				return ActionOutcome{}, fmt.Errorf("invalid status params: %w", err)
			}
		}
		return e.runStatus(ctx, p, emit)
	case ActionVerify:
		var p VerifyParams
		if err := json.Unmarshal(spec.Params, &p); err != nil {
			return ActionOutcome{}, fmt.Errorf("invalid verify params: %w", err)
		}
		return e.runVerify(ctx, p, emit)
	case ActionRegion:
		var p RegionParams
		if err := json.Unmarshal(spec.Params, &p); err != nil {
			return ActionOutcome{}, fmt.Errorf("invalid region params: %w", err)
		}
		return e.runRegion(ctx, p, emit)
	case ActionBlast:
		var p BlastParams
		if err := json.Unmarshal(spec.Params, &p); err != nil {
			return ActionOutcome{}, fmt.Errorf("invalid blast params: %w", err)
		}
		return e.runBlast(ctx, p, emit)
	default:
		return ActionOutcome{}, fmt.Errorf("unsupported action %q", spec.Action)
	}
}

type VaultHealth struct {
	VaultID    string `json:"vault_id"`
	Configured bool   `json:"configured"`
	Reachable  bool   `json:"reachable"`
	Member     bool   `json:"member"`
	Role       string `json:"role,omitempty"`
	Mode       string `json:"mode,omitempty"`
	KeyEpoch   int    `json:"key_epoch,omitempty"`
	Error      string `json:"error,omitempty"`
}

type StatusResult struct {
	KeyState     string        `json:"key_state"`
	IdentityName string        `json:"identity_name,omitempty"`
	SignPubShort string        `json:"sign_pub_short,omitempty"`
	Vaults       []VaultHealth `json:"vaults"`
	BlastAvail   bool          `json:"blastn_available"`
}

func (e *Executor) runStatus(ctx context.Context, p StatusParams, emit *JobEmitter) (ActionOutcome, error) {
	emit.Log("checking local identity and configured vaults...")
	keyState, pub, _ := e.cfg.KeyManager.State("")
	res := StatusResult{
		KeyState: keyState,
		Vaults:   []VaultHealth{},
	}
	if pub != nil {
		res.IdentityName = pub.Name
		if len(pub.SignPub) >= 12 {
			res.SignPubShort = pub.SignPub[:12]
		}
	}
	if _, err := exec.LookPath(e.cfg.BlastBin); err == nil {
		res.BlastAvail = true
	}

	var vaultIDs []string
	if strings.TrimSpace(p.VaultID) != "" {
		vaultIDs = []string{strings.TrimSpace(p.VaultID)}
	} else if e.cfg.VaultRegistry != nil {
		ids, err := e.cfg.VaultRegistry.ListIDs()
		if err != nil {
			return ActionOutcome{}, err
		}
		vaultIDs = ids
	}

	for _, vid := range vaultIDs {
		vh := VaultHealth{VaultID: vid}
		if e.cfg.VaultRegistry == nil {
			vh.Error = ErrVaultNotConfigured.Error()
			res.Vaults = append(res.Vaults, vh)
			continue
		}
		cfg, err := e.cfg.VaultRegistry.Lookup(vid)
		if err != nil {
			vh.Error = err.Error()
			res.Vaults = append(res.Vaults, vh)
			continue
		}
		vh.Configured = true
		id, err := e.cfg.KeyManager.Get(cfg.IdentityPath)
		if err != nil {
			vh.Error = err.Error()
			res.Vaults = append(res.Vaults, vh)
			continue
		}
		sess, err := e.openVaultSession(ctx, vid, cfg, id, "")
		if err != nil {
			vh.Error = err.Error()
			res.Vaults = append(res.Vaults, vh)
			continue
		}
		vh.Reachable = true
		vh.Member = true
		vh.Mode = sess.roster.Mode
		vh.KeyEpoch = sess.roster.KeyEpoch
		myPub := id.Public().SignPub
		for _, m := range sess.roster.Members {
			if m.SignPub == myPub {
				vh.Role = m.Role
				break
			}
		}
		sess.Close()
		emit.Log("vault %s: reachable (mode=%s, epoch=%d, role=%s)", vid, vh.Mode, vh.KeyEpoch, vh.Role)
		res.Vaults = append(res.Vaults, vh)
	}

	emit.Result(res)
	return ActionOutcome{
		Command: "genomehub agent status",
	}, nil
}

func (e *Executor) runVerify(ctx context.Context, p VerifyParams, emit *JobEmitter) (ActionOutcome, error) {
	ref, err := ParseReference(p.Ref)
	if err != nil {
		return ActionOutcome{}, err
	}
	canonicalRef := ref.String()
	outcome := ActionOutcome{
		Inputs:  []RunInput{{Role: "subject", Ref: canonicalRef}},
		Command: fmt.Sprintf("genomehub verify --ref %s", canonicalRef),
	}

	if ref.Kind == RefKindVault {
		sess, vm, err := e.resolveVaultRef(ctx, ref, "", emit)
		if err != nil {
			return outcome, err
		}
		defer sess.Close()

		gotDigest := VaultDatasetDigest(vm)
		if gotDigest != ref.Digest {
			return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, vault manifest computes blake3:%s", ref.Digest, gotDigest)
		}
		emit.Log("manifest digest verified: blake3:%s (%d stream(s), %d bytes)", gotDigest, len(vm.Streams), vm.TotalBytes)

		totalSegs := 0
		for _, st := range vm.Streams {
			totalSegs += len(st.Segments)
		}
		checkedSegs := 0
		for _, st := range vm.Streams {
			if err := ctx.Err(); err != nil {
				return outcome, err
			}
			h := blake3.New()
			var length int64
			for _, seg := range st.Segments {
				if err := ctx.Err(); err != nil {
					return outcome, err
				}
				plain, err := sess.fetchSegment(ctx, seg)
				if err != nil {
					return outcome, fmt.Errorf("stream %s segment %s: %w", st.Name, seg.Hash, err)
				}
				_, _ = h.Write(plain)
				length += int64(len(plain))
				checkedSegs++
			}
			gotHash := "blake3:" + hex.EncodeToString(h.Sum(nil))
			if gotHash != st.Hash {
				return outcome, fmt.Errorf("stream %s hash mismatch: got %s, want %s", st.Name, gotHash, st.Hash)
			}
			emit.Log("OK    %s (%d bp, %d/%d segments)", st.Name, length, checkedSegs, totalSegs)
		}

		res := map[string]any{
			"verified":        true,
			"ref":             canonicalRef,
			"digest":          "blake3:" + gotDigest,
			"streams":         len(vm.Streams),
			"segments":        totalSegs,
			"total_bytes":     vm.TotalBytes,
			"wire_bytes":      sess.wireBytes,
			"format":          vm.Format,
			"vault_key_epoch": sess.roster.KeyEpoch,
		}
		emit.Result(res)
		return outcome, nil
	}

	// Public reference verification against local public store + manifest cache.
	m, s, err := e.openPublicManifest(ref)
	if err != nil {
		return outcome, err
	}
	defer s.Close()

	gotDigest := PublicDatasetDigest(m)
	if gotDigest != ref.Digest {
		return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, public manifest computes blake3:%s", ref.Digest, gotDigest)
	}
	emit.Log("public manifest digest verified: blake3:%s (%d chromosomes)", gotDigest, len(m.Chromosomes))

	totalSegs := 0
	for _, c := range m.Chromosomes {
		if err := ctx.Err(); err != nil {
			return outcome, err
		}
		h := blake3.New()
		for _, seg := range c.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := s.Get(hash)
			if err != nil {
				return outcome, fmt.Errorf("chromosome %s missing segment %s: %w", c.Name, hash, err)
			}
			if store.HashBytes(data) != hash {
				return outcome, fmt.Errorf("chromosome %s corrupted segment %s", c.Name, hash)
			}
			_, _ = h.Write(data)
			totalSegs++
		}
		if got := "blake3:" + hex.EncodeToString(h.Sum(nil)); got != c.Hash {
			return outcome, fmt.Errorf("chromosome %s hash mismatch", c.Name)
		}
		emit.Log("OK    %s (%d bp)", c.Name, c.Length)
	}

	emit.Result(map[string]any{
		"verified":    true,
		"ref":         canonicalRef,
		"digest":      "blake3:" + gotDigest,
		"chromosomes": len(m.Chromosomes),
		"segments":    totalSegs,
		"total_bases": m.TotalBases,
	})
	return outcome, nil
}

func (e *Executor) runRegion(ctx context.Context, p RegionParams, emit *JobEmitter) (ActionOutcome, error) {
	ref, err := ParseReference(p.Ref)
	if err != nil {
		return ActionOutcome{}, err
	}
	if len(p.Regions) == 0 {
		return ActionOutcome{}, fmt.Errorf("at least one region is required (e.g. chr1:1-1000)")
	}
	regions := make([]fasta.Region, 0, len(p.Regions))
	for _, spec := range p.Regions {
		r, err := fasta.ParseRegion(spec)
		if err != nil {
			return ActionOutcome{}, fmt.Errorf("invalid region %q: %w", spec, err)
		}
		regions = append(regions, r)
	}

	canonicalRef := ref.String()
	cmdArgs := []string{"genomehub", "region", "--ref", canonicalRef}
	for _, spec := range p.Regions {
		cmdArgs = append(cmdArgs, "--region", spec)
	}
	outcome := ActionOutcome{
		Inputs:  []RunInput{{Role: "subject", Ref: canonicalRef}},
		Params:  map[string]string{"regions": strings.Join(p.Regions, ",")},
		Command: strings.Join(cmdArgs, " "),
	}

	var extracted []fasta.Chromosome
	if ref.Kind == RefKindVault {
		sess, vm, err := e.resolveVaultRef(ctx, ref, "", emit)
		if err != nil {
			return outcome, err
		}
		defer sess.Close()
		if vm.Format != vault.FormatFASTA {
			return outcome, fmt.Errorf("region extraction requires a FASTA dataset (got %q)", vm.Format)
		}
		if got := VaultDatasetDigest(vm); got != ref.Digest {
			return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, vault manifest computes blake3:%s", ref.Digest, got)
		}

		byName := make(map[string]vault.VaultStream, len(vm.Streams))
		names := make([]string, 0, len(vm.Streams))
		for _, st := range vm.Streams {
			byName[st.Name] = st
			names = append(names, st.Name)
		}

		totalBytes := 0
		for _, r := range regions {
			if err := ctx.Err(); err != nil {
				return outcome, err
			}
			st, ok := byName[r.Chrom]
			if !ok {
				return outcome, fmt.Errorf("chromosome %q not found (available: %s)", r.Chrom, strings.Join(names, ", "))
			}
			start, end, err := r.Resolve(int(st.Length))
			if err != nil {
				return outcome, err
			}
			if totalBytes+(end-start) > maxRegionResponseBytes {
				return outcome, fmt.Errorf("requested region size exceeds browser cap (%d bytes)", maxRegionResponseBytes)
			}
			segLens := make([]int, len(st.Segments))
			for i, seg := range st.Segments {
				segLens[i] = seg.PlainLen
			}
			fi, li, ss, se, err := fasta.OverlappingSegments(segLens, start, end)
			if err != nil {
				return outcome, err
			}
			emit.Log("fetching %d overlapping segment(s) for %s (%s)...", li-fi+1, r.Header(start, end), ref.VaultID)
			var buf []byte
			for i := fi; i <= li; i++ {
				if err := ctx.Err(); err != nil {
					return outcome, err
				}
				plain, err := sess.fetchSegment(ctx, st.Segments[i])
				if err != nil {
					return outcome, err
				}
				buf = append(buf, plain...)
			}
			if se > len(buf) {
				return outcome, fmt.Errorf("decrypted segments shorter than expected (%d < %d)", len(buf), se)
			}
			seq := make([]byte, se-ss)
			copy(seq, buf[ss:se])
			totalBytes += len(seq)
			extracted = append(extracted, fasta.Chromosome{
				Name:     r.Header(start, end),
				Sequence: seq,
			})
		}
	} else {
		m, s, err := e.openPublicManifest(ref)
		if err != nil {
			return outcome, err
		}
		defer s.Close()
		if got := PublicDatasetDigest(m); got != ref.Digest {
			return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, public manifest computes blake3:%s", ref.Digest, got)
		}

		byName := make(map[string]manifest.Chromosome, len(m.Chromosomes))
		names := make([]string, 0, len(m.Chromosomes))
		for _, c := range m.Chromosomes {
			byName[c.Name] = c
			names = append(names, c.Name)
		}
		totalBytes := 0
		for _, r := range regions {
			c, ok := byName[r.Chrom]
			if !ok {
				return outcome, fmt.Errorf("chromosome %q not found (available: %s)", r.Chrom, strings.Join(names, ", "))
			}
			start, end, err := r.Resolve(c.Length)
			if err != nil {
				return outcome, err
			}
			if totalBytes+(end-start) > maxRegionResponseBytes {
				return outcome, fmt.Errorf("requested region size exceeds browser cap (%d bytes)", maxRegionResponseBytes)
			}
			segLens := make([]int, len(c.Segments))
			for i, seg := range c.Segments {
				segLens[i] = seg.Length
			}
			fi, li, ss, se, err := fasta.OverlappingSegments(segLens, start, end)
			if err != nil {
				return outcome, err
			}
			var buf []byte
			for i := fi; i <= li; i++ {
				hash := strings.TrimPrefix(c.Segments[i].Hash, "blake3:")
				data, err := s.Get(hash)
				if err != nil {
					return outcome, err
				}
				buf = append(buf, data...)
			}
			seq := make([]byte, se-ss)
			copy(seq, buf[ss:se])
			totalBytes += len(seq)
			extracted = append(extracted, fasta.Chromosome{
				Name:     r.Header(start, end),
				Sequence: seq,
			})
		}
	}

	var fastaBuf bytes.Buffer
	if err := fasta.WriteTo(&fastaBuf, extracted); err != nil {
		return outcome, err
	}
	outBytes := fastaBuf.Bytes()
	outDigest := "blake3:" + store.HashBytes(outBytes)
	outcome.Outputs = []RunOutput{{
		Name:   "region.fa",
		Digest: outDigest,
		Bytes:  int64(len(outBytes)),
	}}
	emit.Log("extracted %d region(s), %d bytes (%s)", len(extracted), len(outBytes), outDigest[:20]+"...")
	emit.Result(map[string]any{
		"ref":    canonicalRef,
		"fasta":  string(outBytes),
		"digest": outDigest,
		"bytes":  len(outBytes),
	})
	return outcome, nil
}

func (e *Executor) runBlast(ctx context.Context, p BlastParams, emit *JobEmitter) (ActionOutcome, error) {
	if len(p.Refs) == 0 {
		return ActionOutcome{}, fmt.Errorf("at least one subject ref is required")
	}
	if len(p.QueryFASTA) == 0 {
		return ActionOutcome{}, fmt.Errorf("query_fasta is required")
	}
	if len(p.QueryFASTA) > maxBlastQueryBytes {
		return ActionOutcome{}, fmt.Errorf("query_fasta exceeds %d byte limit", maxBlastQueryBytes)
	}
	evalue := strings.TrimSpace(p.Evalue)
	if evalue == "" {
		evalue = "1e-5"
	}
	if !safeEvalueRe.MatchString(evalue) {
		return ActionOutcome{}, fmt.Errorf("invalid evalue %q", p.Evalue)
	}
	task := strings.TrimSpace(p.Task)
	if !allowedBlastTasks[task] {
		return ActionOutcome{}, fmt.Errorf("invalid blast task %q", task)
	}
	blastLabel := filepath.Base(e.cfg.BlastBin)
	if _, err := exec.LookPath(e.cfg.BlastBin); err != nil {
		return ActionOutcome{}, fmt.Errorf("%q not found in PATH (install NCBI BLAST+)", blastLabel)
	}

	refs := make([]Reference, 0, len(p.Refs))
	inputs := make([]RunInput, 0, len(p.Refs)+1)
	cmdParts := []string{"genomehub", "blast"}
	for _, rawRef := range p.Refs {
		ref, err := ParseReference(rawRef)
		if err != nil {
			return ActionOutcome{}, err
		}
		refs = append(refs, ref)
		inputs = append(inputs, RunInput{Role: "subject", Ref: ref.String()})
		cmdParts = append(cmdParts, "--ref", ref.String())
	}

	queryBytes := []byte(p.QueryFASTA)
	queryName := strings.TrimSpace(p.QueryName)
	if queryName == "" {
		queryName = "query.fa"
	}
	queryName = filepath.Base(queryName)
	queryDigest := "blake3:" + store.HashBytes(queryBytes)
	inputs = append(inputs, RunInput{Role: "query", Name: queryName, Digest: queryDigest})

	params := map[string]string{"evalue": evalue}
	cmdParts = append(cmdParts, "--evalue", evalue)
	if task != "" {
		params["task"] = task
		cmdParts = append(cmdParts, "--task", task)
	}
	outcome := ActionOutcome{
		Inputs:  inputs,
		Params:  params,
		Command: strings.Join(cmdParts, " "),
	}

	// Write query FASTA to a 0600 temporary file (never touches LabFlux servers).
	qFile, err := os.CreateTemp("", "gh-agent-query-*.fa")
	if err != nil {
		return outcome, err
	}
	qPath := qFile.Name()
	defer os.Remove(qPath)
	_ = qFile.Chmod(0o600)
	if _, err := qFile.Write(queryBytes); err != nil {
		_ = qFile.Close()
		return outcome, err
	}
	if err := qFile.Close(); err != nil {
		return outcome, err
	}

	chromFilter := map[string]struct{}{}
	for _, c := range p.Chroms {
		if s := strings.TrimSpace(c); s != "" {
			chromFilter[s] = struct{}{}
		}
	}

	cacheMax := strings.TrimSpace(p.CacheMax)
	if cacheMax == "" {
		cacheMax = e.cfg.DefaultCache
	}

	var hitsOut bytes.Buffer
	totalHits := 0

	for idx, ref := range refs {
		if err := ctx.Err(); err != nil {
			return outcome, err
		}
		label := ref.Assembly
		if label == "" {
			label = "blake3:" + ref.Digest[:12]
		}
		emit.Log("[%d/%d] streaming %s into %s (zero-disk pipe)...", idx+1, len(refs), ref.String(), blastLabel)

		pr, pw := io.Pipe()
		streamErrCh := make(chan error, 1)

		if ref.Kind == RefKindVault {
			sess, vm, err := e.resolveVaultRef(ctx, ref, cacheMax, emit)
			if err != nil {
				_ = pr.Close()
				_ = pw.Close()
				return outcome, err
			}
			if got := VaultDatasetDigest(vm); got != ref.Digest {
				sess.Close()
				_ = pr.Close()
				_ = pw.Close()
				return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, vault manifest computes blake3:%s", ref.Digest, got)
			}
			if vm.Format == vault.FormatBlob {
				sess.Close()
				_ = pr.Close()
				_ = pw.Close()
				return outcome, fmt.Errorf("vault dataset format %q cannot be BLASTed", vm.Format)
			}
			go func() {
				defer sess.Close()
				serr := sess.streamToWriter(ctx, vm, pw, vm.Format == vault.FormatFASTQ, chromFilter)
				_ = pw.CloseWithError(serr)
				streamErrCh <- serr
			}()
		} else {
			m, s, err := e.openPublicManifest(ref)
			if err != nil {
				_ = pr.Close()
				_ = pw.Close()
				return outcome, err
			}
			if got := PublicDatasetDigest(m); got != ref.Digest {
				_ = s.Close()
				_ = pr.Close()
				_ = pw.Close()
				return outcome, fmt.Errorf("digest mismatch: reference pins blake3:%s, public manifest computes blake3:%s", ref.Digest, got)
			}
			go func() {
				defer s.Close()
				serr := streamPublicToWriter(ctx, m, s, pw, chromFilter)
				_ = pw.CloseWithError(serr)
				streamErrCh <- serr
			}()
		}

		rawHits, blastErr := e.execBlastn(ctx, qPath, evalue, task, pr)
		_ = pr.Close()
		streamErr := <-streamErrCh
		if streamErr != nil {
			return outcome, fmt.Errorf("stream %s: %w", ref.String(), streamErr)
		}
		if blastErr != nil {
			return outcome, fmt.Errorf("blast %s: %w", ref.String(), blastErr)
		}

		sc := bufio.NewScanner(bytes.NewReader(rawHits))
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			row := label + "\t" + line + "\n"
			if hitsOut.Len()+len(row) > maxBlastOutputBytes {
				return outcome, fmt.Errorf("BLAST output exceeded %d byte cap", maxBlastOutputBytes)
			}
			hitsOut.WriteString(row)
			totalHits++
		}
		if err := sc.Err(); err != nil {
			return outcome, err
		}
	}

	outBytes := hitsOut.Bytes()
	outDigest := "blake3:" + store.HashBytes(outBytes)
	outcome.Outputs = []RunOutput{{
		Name:   "hits.tsv",
		Digest: outDigest,
		Bytes:  int64(len(outBytes)),
	}}
	emit.Log("BLAST complete: %d hit(s), %d bytes (%s)", totalHits, len(outBytes), outDigest[:20]+"...")
	emit.Result(map[string]any{
		"hits_count": totalHits,
		"tsv":        string(outBytes),
		"digest":     outDigest,
		"bytes":      len(outBytes),
	})
	return outcome, nil
}

func (e *Executor) execBlastn(ctx context.Context, queryPath, evalue, task string, subject io.Reader) ([]byte, error) {
	args := []string{"-query", queryPath, "-subject", "-", "-outfmt", "6", "-evalue", evalue}
	if task != "" {
		args = append(args, "-task", task)
	}
	cmd := exec.CommandContext(ctx, e.cfg.BlastBin, args...)
	cmd.Stdin = subject
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s failed: %w: %s", filepath.Base(e.cfg.BlastBin), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// --- Vault client helpers (using existing internal/vault primitives) ---

type vaultSession struct {
	client       *http.Client
	base         string
	id           *vault.Identity
	roster       *vault.Roster
	vaultKeys    [][32]byte
	cacheStore   *store.Store
	releaseCache func()
	wireBytes    int64
}

func (vs *vaultSession) Close() {
	if vs.releaseCache != nil {
		vs.releaseCache()
		vs.releaseCache = nil
		vs.cacheStore = nil
		return
	}
	if vs.cacheStore != nil {
		_ = vs.cacheStore.Close()
		vs.cacheStore = nil
	}
}

func (vs *vaultSession) signedGET(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vs.base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("vault request failed")
	}
	vault.SignRequest(req, vs.id)
	resp, err := vs.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Never leak internal LAN/Tailscale vault server URLs (present in *url.Error.URL)
		// into RunRecord.Error or browser-visible responses (ADR 0008).
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			return nil, fmt.Errorf("vault server unreachable: %s", sanitizeVaultTransportErr(ue.Err, vs.base))
		}
		return nil, fmt.Errorf("vault server unreachable")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("vault response read failed")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("vault GET %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func sanitizeVaultTransportErr(err error, baseURL string) string {
	msg := err.Error()
	if u, perr := url.Parse(baseURL); perr == nil && u.Host != "" {
		msg = strings.ReplaceAll(msg, u.Host, "<vault-server>")
	}
	msg = strings.ReplaceAll(msg, baseURL, "<vault-server>")
	return msg
}

func (e *Executor) openVaultSession(ctx context.Context, expectedVaultID string, cfg VaultConfig, id *vault.Identity, cacheMax string) (*vaultSession, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")
	tmp := &vaultSession{client: e.cfg.HTTPClient, base: base, id: id}
	rosterBytes, err := tmp.signedGET(ctx, "/vault.json")
	if err != nil {
		return nil, fmt.Errorf("fetch vault roster: %w", err)
	}
	var r vault.Roster
	if err := json.Unmarshal(rosterBytes, &r); err != nil {
		return nil, fmt.Errorf("parse vault roster: %w", err)
	}
	if expectedVaultID != "" && r.VaultID != expectedVaultID {
		return nil, fmt.Errorf("vault server returned vault %q, expected %q", r.VaultID, expectedVaultID)
	}
	vDir := filepath.Join(e.cfg.GenomeHubDir, "vaults", r.VaultID)
	trustPath := filepath.Join(vDir, "trust.json")
	if _, err := vault.VerifyAndPinRoster(trustPath, &r, cfg.AdminKey); err != nil {
		return nil, err
	}
	keys, err := r.UnwrapVaultKeysOrdered(id)
	if err != nil {
		return nil, fmt.Errorf("unlock vault %q: %w", r.VaultID, err)
	}

	var cs *store.Store
	var releaseCache func()
	effCache := strings.TrimSpace(cacheMax)
	if effCache == "" {
		effCache = strings.TrimSpace(cfg.CacheMax)
	}
	if effCache != "" {
		maxBytes, err := parseByteSize(effCache)
		if err != nil {
			return nil, fmt.Errorf("invalid cache_max %q: %w", effCache, err)
		}
		if maxBytes > 0 {
			cachePath := filepath.Join(vDir, "cache")
			cs, releaseCache, err = e.acquireCache(cachePath, maxBytes)
			if err != nil {
				return nil, fmt.Errorf("open vault cache: %w", err)
			}
		}
	}

	tmp.roster = &r
	tmp.vaultKeys = keys
	tmp.cacheStore = cs
	tmp.releaseCache = releaseCache
	return tmp, nil
}

func (e *Executor) resolveVaultRef(ctx context.Context, ref Reference, cacheMax string, emit *JobEmitter) (*vaultSession, *vault.VaultManifest, error) {
	if e.cfg.VaultRegistry == nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrVaultNotConfigured, ref.VaultID)
	}
	cfg, err := e.cfg.VaultRegistry.Lookup(ref.VaultID)
	if err != nil {
		return nil, nil, err
	}
	id, err := e.cfg.KeyManager.Get(cfg.IdentityPath)
	if err != nil {
		return nil, nil, err
	}
	sess, err := e.openVaultSession(ctx, ref.VaultID, cfg, id, cacheMax)
	if err != nil {
		return nil, nil, err
	}

	// Fast path when assembly name is present.
	if ref.Assembly != "" {
		vm, err := sess.fetchManifestByAssembly(ctx, ref.Assembly)
		if err != nil {
			sess.Close()
			return nil, nil, err
		}
		return sess, vm, nil
	}

	// Digest-only path (assembly name intentionally omitted from LabFlux):
	// scan encrypted manifests in the vault and match by canonical plaintext digest.
	emit.Log("resolving digest-only reference in vault %s...", ref.VaultID)
	vm, err := sess.fetchManifestByDigest(ctx, ref.Digest)
	if err != nil {
		sess.Close()
		return nil, nil, err
	}
	return sess, vm, nil
}

func (vs *vaultSession) fetchManifestByAssembly(ctx context.Context, assembly string) (*vault.VaultManifest, error) {
	var lastErr error
	for _, k := range vs.vaultKeys {
		opaqueID := vault.OpaqueManifestID(k, assembly)
		enc, err := vs.signedGET(ctx, "/manifests/"+opaqueID)
		if err != nil {
			lastErr = err
			continue
		}
		vm, err := vault.OpenManifest(k, enc)
		if err != nil {
			lastErr = err
			continue
		}
		return vm, nil
	}
	return nil, fmt.Errorf("fetch manifest for %q: %w", assembly, lastErr)
}

func (vs *vaultSession) fetchManifestByDigest(ctx context.Context, digestHex string) (*vault.VaultManifest, error) {
	raw, err := vs.signedGET(ctx, "/manifests")
	if err != nil {
		return nil, err
	}
	var list struct {
		Manifests []string `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, opaqueID := range list.Manifests {
		enc, err := vs.signedGET(ctx, "/manifests/"+opaqueID)
		if err != nil {
			continue
		}
		for _, k := range vs.vaultKeys {
			vm, err := vault.OpenManifest(k, enc)
			if err != nil {
				continue
			}
			if VaultDatasetDigest(vm) == digestHex {
				return vm, nil
			}
			break
		}
	}
	return nil, fmt.Errorf("no dataset in vault %q matches blake3:%s", vs.roster.VaultID, digestHex)
}

func (vs *vaultSession) fetchSegment(ctx context.Context, seg vault.VaultSegment) ([]byte, error) {
	hash := strings.TrimPrefix(seg.Hash, "blake3:")
	var blob []byte
	var err error
	if vs.cacheStore != nil {
		blob, err = vs.cacheStore.Get(hash)
	}
	if len(blob) == 0 || err != nil {
		blob, err = vs.signedGET(ctx, "/segments/"+hash)
		if err != nil {
			return nil, err
		}
		vs.wireBytes += int64(len(blob))
		if store.HashBytes(blob) != hash {
			return nil, fmt.Errorf("encrypted segment %s BLAKE3 mismatch", hash)
		}
		if vs.cacheStore != nil {
			_, _ = vs.cacheStore.Put(blob)
		}
	}
	segKey, err := seg.DecodeKey()
	if err != nil {
		return nil, err
	}
	return vault.OpenSegment(blob, segKey)
}

func (vs *vaultSession) streamToWriter(ctx context.Context, vm *vault.VaultManifest, dst io.Writer, stripQual bool, chromFilter map[string]struct{}) error {
	if vm.Format == vault.FormatFASTA {
		for _, st := range vm.Streams {
			if len(chromFilter) > 0 {
				if _, ok := chromFilter[st.Name]; !ok {
					continue
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			seq := make([]byte, 0, min(int(st.Length), 16<<20))
			for _, seg := range st.Segments {
				if err := ctx.Err(); err != nil {
					return err
				}
				plain, err := vs.fetchSegment(ctx, seg)
				if err != nil {
					return err
				}
				seq = append(seq, plain...)
			}
			if got := "blake3:" + store.HashBytes(seq); got != st.Hash {
				return fmt.Errorf("stream %s integrity check failed", st.Name)
			}
			if err := fasta.WriteTo(dst, []fasta.Chromosome{{Name: st.Name, Sequence: seq}}); err != nil {
				return err
			}
		}
		return nil
	}

	if stripQual && vm.Format == vault.FormatFASTQ {
		pr, pw := io.Pipe()
		errCh := make(chan error, 1)
		go func() {
			_, serr := vault.StripFASTQQuality(pr, dst)
			_ = pr.CloseWithError(serr)
			errCh <- serr
		}()

		var writeErr error
		for _, st := range vm.Streams {
			hPlain := blake3.New()
			for _, seg := range st.Segments {
				if err := ctx.Err(); err != nil {
					writeErr = err
					break
				}
				plain, err := vs.fetchSegment(ctx, seg)
				if err != nil {
					writeErr = err
					break
				}
				_, _ = hPlain.Write(plain)
				if _, err := pw.Write(plain); err != nil {
					writeErr = err
					break
				}
			}
			if writeErr != nil {
				break
			}
			if got := "blake3:" + hex.EncodeToString(hPlain.Sum(nil)); got != st.Hash {
				writeErr = fmt.Errorf("stream %s integrity check failed", st.Name)
				break
			}
		}
		_ = pw.CloseWithError(writeErr)
		stripErr := <-errCh
		if writeErr != nil {
			return writeErr
		}
		return stripErr
	}

	return fmt.Errorf("unsupported vault stream format %q", vm.Format)
}

func (e *Executor) openPublicManifest(ref Reference) (*manifest.Manifest, *store.Store, error) {
	mPath := filepath.Join(e.cfg.GenomeHubDir, "manifests", ref.Assembly+".manifest.json")
	m, err := manifest.Read(mPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("public manifest %q is not cached locally", ref.Assembly)
		}
		return nil, nil, fmt.Errorf("read local public manifest %q failed", ref.Assembly)
	}
	s, err := store.OpenWait(filepath.Join(e.cfg.GenomeHubDir, "segments"), 5*time.Second, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("open local public segment store failed")
	}
	return m, s, nil
}

func streamPublicToWriter(ctx context.Context, m *manifest.Manifest, s *store.Store, dst io.Writer, chromFilter map[string]struct{}) error {
	for _, c := range m.Chromosomes {
		if len(chromFilter) > 0 {
			if _, ok := chromFilter[c.Name]; !ok {
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		seq := make([]byte, 0, min(c.Length, 16<<20))
		for _, seg := range c.Segments {
			hash := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := s.Get(hash)
			if err != nil {
				return err
			}
			seq = append(seq, data...)
		}
		if got := "blake3:" + store.HashBytes(seq); got != c.Hash {
			return fmt.Errorf("chromosome %s integrity check failed", c.Name)
		}
		if err := fasta.WriteTo(dst, []fasta.Chromosome{{Name: c.Name, Sequence: seq}}); err != nil {
			return err
		}
	}
	return nil
}

func parseByteSize(s string) (int64, error) {
	raw := strings.ToUpper(strings.TrimSpace(s))
	if raw == "" || raw == "0" {
		return 0, nil
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(raw, "TB"):
		mult = 1 << 40
		raw = strings.TrimSuffix(raw, "TB")
	case strings.HasSuffix(raw, "GB"):
		mult = 1 << 30
		raw = strings.TrimSuffix(raw, "GB")
	case strings.HasSuffix(raw, "MB"):
		mult = 1 << 20
		raw = strings.TrimSuffix(raw, "MB")
	case strings.HasSuffix(raw, "KB"):
		mult = 1 << 10
		raw = strings.TrimSuffix(raw, "KB")
	case strings.HasSuffix(raw, "B"):
		raw = strings.TrimSuffix(raw, "B")
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid byte size %q", s)
	}
	return int64(n * float64(mult)), nil
}

// StructuredErrorCode maps known agent errors to machine-readable codes for LabFlux UI.
func StructuredErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrKeyLocked):
		return "locked"
	case errors.Is(err, ErrVaultNotConfigured):
		return "vault_not_configured"
	case errors.Is(err, ErrPairNotFound):
		return "pair_not_found"
	case errors.Is(err, ErrPairPending):
		return "pair_pending"
	case errors.Is(err, ErrPairDenied):
		return "pair_denied"
	case errors.Is(err, ErrPairMismatch):
		return "pair_mismatch"
	case errors.Is(err, ErrJobNotFound):
		return "job_not_found"
	default:
		return "error"
	}
}
