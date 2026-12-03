package p2pnat

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/quic-go/quic-go"
)

func makeTestSegment(tb testing.TB, size int) (string, []byte, map[string][]byte) {
	tb.Helper()
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		tb.Fatal(err)
	}
	h := HashBytes(buf)
	return h, buf, map[string][]byte{h: buf}
}

func TestLibp2pDirectAndRelayedSegmentFetch(t *testing.T) {
	ctx := context.Background()
	hash, want, store := makeTestSegment(t, 64*1024)

	relayHost, err := NewLibp2pRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer relayHost.Close()

	seeder, err := NewLibp2pPeer(store)
	if err != nil {
		t.Fatal(err)
	}
	defer seeder.Close()

	downloader, err := NewLibp2pPeer(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer downloader.Close()

	// 1. Direct QUIC fetch
	if err := downloader.Connect(ctx, peer.AddrInfo{ID: seeder.ID(), Addrs: seeder.Addrs()}); err != nil {
		t.Fatalf("direct connect: %v", err)
	}
	got, err := FetchSegmentLibp2p(ctx, downloader, seeder.ID(), hash)
	if err != nil {
		t.Fatalf("direct fetch: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("direct payload mismatch")
	}

	// 2. Relayed Circuit v2 fetch (simulating NATed seeder reachable ONLY via relay)
	relayedAddr, err := ReserveRelay(ctx, seeder, relayHost)
	if err != nil {
		t.Fatalf("reserve relay: %v", err)
	}
	downloader2, err := NewLibp2pPeer(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer downloader2.Close()

	info, err := peer.AddrInfoFromP2pAddr(relayedAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := downloader2.Connect(ctx, *info); err != nil {
		t.Fatalf("connect via relay: %v", err)
	}
	gotRelayed, err := FetchSegmentLibp2p(ctx, downloader2, seeder.ID(), hash)
	if err != nil {
		t.Fatalf("relayed fetch: %v", err)
	}
	if !bytes.Equal(gotRelayed, want) {
		t.Fatalf("relayed payload mismatch")
	}
}

func TestQUICDirectSegmentFetch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hash, want, store := makeTestSegment(t, 64*1024)

	srv, err := StartQUICServer(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	conn, err := DialQUIC(ctx, srv.Addr())
	if err != nil {
		t.Fatalf("DialQUIC: %v", err)
	}
	defer conn.CloseWithError(0, "done")

	got, err := FetchSegmentQUIC(ctx, conn, hash)
	if err != nil {
		t.Fatalf("FetchSegmentQUIC: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("QUIC payload mismatch")
	}
}

func TestMemoryFootprintComparison(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _, store := makeTestSegment(t, 64*1024)

	measure := func(fn func() func()) uint64 {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		cleanup := fn()
		runtime.GC()
		runtime.ReadMemStats(&after)
		cleanup()
		if after.HeapAlloc > before.HeapAlloc {
			return after.HeapAlloc - before.HeapAlloc
		}
		return 0
	}

	httpMem := measure(func() func() {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := strings.TrimPrefix(r.URL.Path, "/segments/")
			_, _ = w.Write(store[h])
		}))
		return s.Close
	})
	quicMem := measure(func() func() {
		s, err := StartQUICServer(ctx, store)
		if err != nil {
			t.Fatal(err)
		}
		return func() { _ = s.Close() }
	})
	libp2pMem := measure(func() func() {
		h, err := NewLibp2pPeer(store)
		if err != nil {
			t.Fatal(err)
		}
		return func() { _ = h.Close() }
	})

	t.Logf("Idle server HeapAlloc delta: HTTP=%d KB, QUIC=%d KB, libp2p=%d KB",
		httpMem/1024, quicMem/1024, libp2pMem/1024)
}

func BenchmarkSteadyFetch64KB_HTTP(b *testing.B) {
	hash, _, store := makeTestSegment(b, 64*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := strings.TrimPrefix(r.URL.Path, "/segments/")
		_, _ = w.Write(store[h])
	}))
	defer srv.Close()
	client := srv.Client()

	b.SetBytes(64 * 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := client.Get(srv.URL + "/segments/" + hash)
		if err != nil {
			b.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || HashBytes(body) != hash {
			b.Fatalf("bad http segment")
		}
	}
}

func BenchmarkSteadyFetch64KB_QUIC(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hash, _, store := makeTestSegment(b, 64*1024)

	srv, err := StartQUICServer(ctx, store)
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()
	conn, err := DialQUIC(ctx, srv.Addr())
	if err != nil {
		b.Fatal(err)
	}
	defer conn.CloseWithError(0, "done")

	b.SetBytes(64 * 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := FetchSegmentQUIC(ctx, conn, hash); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSteadyFetch64KB_Libp2p(b *testing.B) {
	ctx := context.Background()
	hash, _, store := makeTestSegment(b, 64*1024)

	seeder, err := NewLibp2pPeer(store)
	if err != nil {
		b.Fatal(err)
	}
	defer seeder.Close()
	dl, err := NewLibp2pPeer(nil)
	if err != nil {
		b.Fatal(err)
	}
	defer dl.Close()
	if err := dl.Connect(ctx, peer.AddrInfo{ID: seeder.ID(), Addrs: seeder.Addrs()}); err != nil {
		b.Fatal(err)
	}

	b.SetBytes(64 * 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := FetchSegmentLibp2p(ctx, dl, seeder.ID(), hash); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConnectAndFetch64KB_HTTP(b *testing.B) {
	hash, _, store := makeTestSegment(b, 64*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := strings.TrimPrefix(r.URL.Path, "/segments/")
		_, _ = w.Write(store[h])
	}))
	defer srv.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr := &http.Transport{DisableKeepAlives: true}
		client := &http.Client{Transport: tr}
		resp, err := client.Get(srv.URL + "/segments/" + hash)
		if err != nil {
			b.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		tr.CloseIdleConnections()
		if err != nil || HashBytes(body) != hash {
			b.Fatalf("bad http segment")
		}
	}
}

func BenchmarkConnectAndFetch64KB_QUIC(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hash, _, store := makeTestSegment(b, 64*1024)

	srv, err := StartQUICServer(ctx, store)
	if err != nil {
		b.Fatal(err)
	}
	defer srv.Close()

	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		b.Fatal(err)
	}
	tr := &quic.Transport{Conn: udpConn}
	defer tr.Close()

	raddr, err := net.ResolveUDPAddr("udp4", srv.Addr())
	if err != nil {
		b.Fatal(err)
	}
	tlsCfg := &tls.Config{InsecureSkipVerify: true, NextProtos: []string{quicALPN}}
	qCfg := &quic.Config{MaxIdleTimeout: 10 * time.Second}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conn, err := tr.Dial(ctx, raddr, tlsCfg, qCfg)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := FetchSegmentQUIC(ctx, conn, hash); err != nil {
			b.Fatal(err)
		}
		_ = conn.CloseWithError(0, "done")
	}
}

func BenchmarkConnectAndFetch64KB_Libp2p(b *testing.B) {
	ctx := context.Background()
	hash, _, store := makeTestSegment(b, 64*1024)

	seeder, err := NewLibp2pPeer(store)
	if err != nil {
		b.Fatal(err)
	}
	defer seeder.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dl, err := NewLibp2pPeer(nil)
		if err != nil {
			b.Fatal(err)
		}
		if err := dl.Connect(ctx, peer.AddrInfo{ID: seeder.ID(), Addrs: seeder.Addrs()}); err != nil {
			b.Fatal(err)
		}
		if _, err := FetchSegmentLibp2p(ctx, dl, seeder.ID(), hash); err != nil {
			b.Fatal(err)
		}
		_ = dl.Close()
	}
}
