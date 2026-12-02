package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
	"github.com/luizeduardocarvalho/genomehub/internal/delta"
	"github.com/luizeduardocarvalho/genomehub/internal/fasta"
	"github.com/luizeduardocarvalho/genomehub/internal/fmindex"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
	"github.com/luizeduardocarvalho/genomehub/internal/jobs"
	"github.com/luizeduardocarvalho/genomehub/internal/manifest"
	"github.com/luizeduardocarvalho/genomehub/internal/sign"
	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/luizeduardocarvalho/genomehub/internal/tracker"
)

// TestE2ESignedPublishSwarmDownloadAndVerify exercises the full signed network
// lifecycle across tracker, origin, peer, contributor, and downloader:
//
//	keygen -> import -> authenticated publish -> origin auto-sign ->
//	peer seeds via tracker -> signed swarm download -> FASTA verify ->
//	signed delta download -> tamper rejection.
func TestE2ESignedPublishSwarmDownloadAndVerify(t *testing.T) {
	tmp := t.TempDir()

	// Save & restore cmd globals modified by CLI runners.
	origStore := storeDir
	origToken := authToken
	origRT := cmdHTTP.Transport
	t.Cleanup(func() {
		storeDir = origStore
		authToken = origToken
		cmdHTTP.Transport = origRT
		importFasta, importOrganism, importAssembly, importOutput = "", "", "", ""
		importMinChunk, importMaxChunk = 4096, 65536
		publishManifest, publishServer, publishParallel = "", "", 8
		downloadServer, downloadTracker, downloadAssembly, downloadOutput = "", "", "", ""
		downloadParallel, downloadVerifyKey = 8, ""
		verifyOriginal, verifyReconstructed = "", ""
	})

	// 1. Generate signing keypair.
	signer, err := sign.Generate()
	if err != nil {
		t.Fatalf("sign.Generate: %v", err)
	}
	pubHex := signer.PublicHex()

	// 2. Contributor imports genome REF locally.
	refChroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: synthSeq(42, 18000)},
		{Name: "chr2", Sequence: synthSeq(43, 12000)},
	}
	refFA := writeTestFASTA(t, tmp, "REF.fa", refChroms)
	refManifestPath := filepath.Join(tmp, "REF.manifest.json")

	contribStoreDir := filepath.Join(tmp, "contrib-store")
	storeDir = contribStoreDir
	importFasta = refFA
	importOrganism = "Arabidopsis thaliana"
	importAssembly = "REF"
	importOutput = refManifestPath
	importMinChunk = 2048
	importMaxChunk = 8192
	if err := runImport(nil, nil); err != nil {
		t.Fatalf("import REF: %v", err)
	}

	// 3. Spin up live tracker and origin (with ed25519 signer + bearer auth).
	tr := tracker.NewRegistry(time.Minute)
	trSrv := httptest.NewServer(tr.Handler())
	defer trSrv.Close()

	originStore, err := store.Open(filepath.Join(tmp, "origin-store"))
	if err != nil {
		t.Fatalf("open origin store: %v", err)
	}
	defer originStore.Close()
	originCatDir := filepath.Join(tmp, "origin-catalog")
	if err := os.MkdirAll(originCatDir, 0o755); err != nil {
		t.Fatalf("mkdir origin catalog: %v", err)
	}
	originCat, err := httpapi.ScanCatalog(originCatDir)
	if err != nil {
		t.Fatalf("scan origin catalog: %v", err)
	}
	originHandler := httpapi.ControlAuth("publish-secret-123", httpapi.NewHandler(
		originStore, originCat, "", "", originCatDir, "",
		httpapi.WithSigner(signer),
	))
	originSrv := httptest.NewServer(originHandler)
	defer originSrv.Close()

	// 4. Contributor publishes REF to origin using bearer auth.
	bt := &bearerTransport{rt: http.DefaultTransport, token: "publish-secret-123"}
	cmdHTTP.Transport = bt
	authToken = "publish-secret-123"
	publishManifest = refManifestPath
	publishServer = originSrv.URL
	publishParallel = 4
	if err := runPublish(nil, nil); err != nil {
		t.Fatalf("runPublish(first): %v", err)
	}
	// Re-publishing is idempotent (all segments already present on origin).
	if err := runPublish(nil, nil); err != nil {
		t.Fatalf("runPublish(second): %v", err)
	}

	// Verify origin serves a valid signature for the published manifest.
	sigResp, err := http.Get(originSrv.URL + "/genomes/REF/manifest.sig")
	if err != nil {
		t.Fatalf("GET manifest.sig: %v", err)
	}
	sigResp.Body.Close()
	if sigResp.StatusCode != http.StatusOK {
		t.Fatalf("manifest.sig status = %d, want 200", sigResp.StatusCode)
	}

	// 5. Spin up a peer holding REF's segments and announce it to the tracker.
	peerStore, err := store.Open(filepath.Join(tmp, "peer-store"))
	if err != nil {
		t.Fatalf("open peer store: %v", err)
	}
	defer peerStore.Close()
	refM, err := manifest.Read(refManifestPath)
	if err != nil {
		t.Fatalf("read REF manifest: %v", err)
	}
	var peerHashes []string
	for _, c := range refM.Chromosomes {
		for _, seg := range c.Segments {
			h := strings.TrimPrefix(seg.Hash, "blake3:")
			data, err := originStore.Get(h)
			if err != nil {
				t.Fatalf("origin missing segment %s: %v", h, err)
			}
			if _, err := peerStore.Put(data); err != nil {
				t.Fatalf("peer put %s: %v", h, err)
			}
			peerHashes = append(peerHashes, h)
		}
	}
	peerCat, _ := httpapi.ScanCatalog(t.TempDir())
	peerSrv := httptest.NewServer(httpapi.NewHandler(peerStore, peerCat, "", "", "", ""))
	defer peerSrv.Close()

	// Announce peer to tracker via HTTP POST /announce.
	annBody, _ := json.Marshal(map[string]any{
		"node_id": "peer-1",
		"address": peerSrv.URL,
		"kind":    "node",
		"hashes":  peerHashes,
	})
	annResp, err := http.Post(trSrv.URL+"/announce", "application/json", bytes.NewReader(annBody))
	if err != nil {
		t.Fatalf("POST /announce: %v", err)
	}
	annResp.Body.Close()
	if annResp.StatusCode != http.StatusNoContent {
		t.Fatalf("announce status = %d, want 204", annResp.StatusCode)
	}

	// 6. Client downloads REF through the swarm with --verify-key and verifies output.
	clientStoreDir := filepath.Join(tmp, "client-store")
	storeDir = clientStoreDir
	cmdHTTP.Transport = http.DefaultTransport // client has no publish token
	authToken = ""

	dlRefOut := filepath.Join(tmp, "REF.downloaded.fa")
	downloadServer = originSrv.URL
	downloadTracker = trSrv.URL
	downloadAssembly = "REF"
	downloadOutput = dlRefOut
	downloadParallel = 4
	downloadVerifyKey = pubHex
	if err := runDownload(nil, nil); err != nil {
		t.Fatalf("runDownload(REF): %v", err)
	}

	verifyOriginal = refFA
	verifyReconstructed = dlRefOut
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("runVerify(REF): %v", err)
	}

	// 7. Install a signed delta genome QRY against REF on origin and verify signed delta download.
	qryChroms := []fasta.Chromosome{
		{Name: "chr1", Sequence: append([]byte{}, refChroms[0].Sequence...)},
		{Name: "chr2", Sequence: append([]byte{}, refChroms[1].Sequence...)},
	}
	qryChroms[0].Sequence[500] = 'T'
	if refChroms[0].Sequence[500] == 'T' {
		qryChroms[0].Sequence[500] = 'G'
	}
	qryFA := writeTestFASTA(t, tmp, "QRY.fa", qryChroms)

	blocks := []aligner.Block{
		{
			QueryName: "chr1", QueryStart: 0, QueryEnd: len(qryChroms[0].Sequence),
			TargetName: "chr1", TargetStart: 0, TargetEnd: len(refChroms[0].Sequence),
			Strand: "+", CIGAR: "500=1X17499=",
		},
		{
			QueryName: "chr2", QueryStart: 0, QueryEnd: len(qryChroms[1].Sequence),
			TargetName: "chr2", TargetStart: 0, TargetEnd: len(refChroms[1].Sequence),
			Strand: "+", CIGAR: "12000=",
		},
	}
	d := delta.Build("QRY", "REF", refChroms, qryChroms, blocks)
	ghdPath := filepath.Join(originCatDir, "QRY.delta.ghd")
	if err := d.WriteBinary(ghdPath); err != nil {
		t.Fatalf("WriteBinary(QRY): %v", err)
	}
	rawGHD, err := os.ReadFile(ghdPath)
	if err != nil {
		t.Fatalf("read QRY.delta.ghd: %v", err)
	}
	if err := os.WriteFile(ghdPath+".sig", signer.Sign(rawGHD), 0o644); err != nil {
		t.Fatalf("write QRY.delta.ghd.sig: %v", err)
	}

	// Re-scan origin catalog and serve with the newly added signed delta.
	originCat2, err := httpapi.ScanCatalog(originCatDir)
	if err != nil {
		t.Fatalf("rescan origin catalog: %v", err)
	}
	originSrv2 := httptest.NewServer(httpapi.NewHandler(
		originStore, originCat2, "", "", originCatDir, "",
		httpapi.WithSigner(signer),
	))
	defer originSrv2.Close()

	dlQryOut := filepath.Join(tmp, "QRY.downloaded.fa")
	downloadServer = originSrv2.URL
	downloadTracker = trSrv.URL
	downloadAssembly = "QRY"
	downloadOutput = dlQryOut
	downloadVerifyKey = pubHex
	if err := runDownload(nil, nil); err != nil {
		t.Fatalf("runDownload(QRY delta): %v", err)
	}

	verifyOriginal = qryFA
	verifyReconstructed = dlQryOut
	if err := runVerify(nil, nil); err != nil {
		t.Fatalf("runVerify(QRY delta): %v", err)
	}

	// 8. Tampering with QRY.delta.ghd must be rejected by --verify-key.
	tampered := append([]byte{}, rawGHD...)
	tampered[len(tampered)-1] ^= 0xff
	if err := os.WriteFile(ghdPath, tampered, 0o644); err != nil {
		t.Fatalf("write tampered delta: %v", err)
	}
	downloadOutput = filepath.Join(tmp, "QRY.tampered.fa")
	if err := runDownload(nil, nil); err == nil {
		t.Fatal("expected tampered signed delta to be rejected")
	}
}

// TestE2EDistributedTiledAlignment exercises the coordinator + multi-worker
// HTTP lifecycle end-to-end: tiled job enqueue, concurrent worker claims,
// heartbeats, FM-index MEM discovery, bogus MEM rejection, and verified
// result persistence.
func TestE2EDistributedTiledAlignment(t *testing.T) {
	tmp := t.TempDir()

	shared1 := synthSeq(501, 80)
	shared2 := synthSeq(502, 70)
	targetSeqs := map[string][]byte{
		"tchr1": bytes.Join([][]byte{synthSeq(1, 40), shared1, synthSeq(2, 40), shared2, synthSeq(3, 40)}, nil),
	}
	querySeqs := map[string][]byte{
		"qchr1": bytes.Join([][]byte{synthSeq(4, 30), shared1, synthSeq(5, 30)}, nil),
		"qchr2": bytes.Join([][]byte{synthSeq(6, 30), shared2, synthSeq(7, 30)}, nil),
	}

	q := jobs.NewQueue(30 * time.Second)
	resolver := func(assembly string) (map[string][]byte, error) {
		switch assembly {
		case "TARGET":
			return targetSeqs, nil
		case "QUERY":
			return querySeqs, nil
		default:
			return nil, os.ErrNotExist
		}
	}
	memDir := filepath.Join(tmp, "mems")
	coord := jobs.NewCoordinator(q, resolver, memDir)
	coordSrv := httptest.NewServer(coord.Handler())
	defer coordSrv.Close()

	// 1. Enqueue a 2-tile alignment job (one tile per query chromosome).
	enqBody, _ := json.Marshal(map[string]any{
		"target":    "TARGET",
		"query":     "QUERY",
		"preset":    "asm20",
		"min_exact": 40,
		"tile":      true,
	})
	resp, err := http.Post(coordSrv.URL+"/jobs/enqueue", "application/json", bytes.NewReader(enqBody))
	if err != nil {
		t.Fatalf("POST /jobs/enqueue: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /jobs/enqueue status = %d, want 200", resp.StatusCode)
	}

	// 2. Run 2 concurrent workers claiming, heartbeating, computing real FM-index MEMs,
	// and injecting one forged MEM each to verify coordinator filtering.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, workerID := range []string{"worker-1", "worker-2"} {
		wg.Add(1)
		go func(wid string) {
			defer wg.Done()
			for {
				job, ok, err := claimJob(coordSrv.URL, wid)
				if err != nil {
					errs <- err
					return
				}
				if !ok {
					return
				}
				if err := heartbeatJob(coordSrv.URL, job.ID, wid); err != nil {
					errs <- err
					return
				}

				// Compute real exact matches via FM-index on the claimed tile.
				tseq := targetSeqs["tchr1"]
				qseq := querySeqs[job.QueryChrom]
				rawMems := fmindex.New(tseq, qseq).FindMEMs(job.MinExact)
				var submitted []jobs.MEM
				for _, m := range rawMems {
					submitted = append(submitted, jobs.MEM{
						TargetChrom: "tchr1",
						TargetStart: m.TargetStart,
						QueryChrom:  job.QueryChrom,
						QueryStart:  m.QueryStart,
						Length:      m.Len(),
						Strand:      "+",
					})
				}
				// Append one forged MEM that must be dropped by the coordinator.
				submitted = append(submitted, jobs.MEM{
					TargetChrom: "tchr1",
					TargetStart: 0,
					QueryChrom:  job.QueryChrom,
					QueryStart:  0,
					Length:      job.MinExact,
					Strand:      "+",
				})

				res, err := submitMEMs(coordSrv.URL, job.ID, wid, submitted)
				if err != nil {
					errs <- err
					return
				}
				if res.Valid != len(rawMems) || res.Found != len(submitted) {
					errs <- os.ErrInvalid
					return
				}
			}
		}(workerID)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("worker error: %v", err)
	}

	// 3. Verify both tiles reached "done" and persisted verified MEM files.
	listResp, err := http.Get(coordSrv.URL + "/jobs")
	if err != nil {
		t.Fatalf("GET /jobs: %v", err)
	}
	defer listResp.Body.Close()
	var listed []jobs.Job
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode /jobs: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("listed jobs = %d, want 2", len(listed))
	}
	for _, j := range listed {
		if j.State != jobs.Done {
			t.Fatalf("job %s (%s) state = %s, want done", j.ID, j.QueryChrom, j.State)
		}
		if j.Valid < 1 {
			t.Fatalf("job %s (%s) valid = %d, want >= 1", j.ID, j.QueryChrom, j.Valid)
		}
	}

	entries, err := os.ReadDir(memDir)
	if err != nil {
		t.Fatalf("readdir mems: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("persisted MEM files = %d, want 2 (one per tile)", len(entries))
	}
}
