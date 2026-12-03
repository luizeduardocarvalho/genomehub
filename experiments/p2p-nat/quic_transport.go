package p2pnat

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

const quicALPN = "genomehub-seg-v1"

// QUICServer serves content-addressed segments over raw QUIC streams using an
// ephemeral self-signed Ed25519 TLS 1.3 cert (content trust comes from BLAKE3).
type QUICServer struct {
	ln    *quic.Listener
	store map[string][]byte
}

func ephemeralTLSConfig() (*tls.Config, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, priv.Public(), priv)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		NextProtos:   []string{quicALPN},
	}, nil
}

// StartQUICServer binds a UDP socket on 127.0.0.1:0 and serves segments over QUIC.
func StartQUICServer(ctx context.Context, store map[string][]byte) (*QUICServer, error) {
	tlsCfg, err := ephemeralTLSConfig()
	if err != nil {
		return nil, err
	}
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, err
	}
	ln, err := quic.Listen(udpConn, tlsCfg, &quic.Config{MaxIdleTimeout: 30 * time.Second})
	if err != nil {
		udpConn.Close()
		return nil, err
	}
	s := &QUICServer{ln: ln, store: store}
	go s.serve(ctx)
	return s, nil
}

func (s *QUICServer) Addr() string {
	return s.ln.Addr().String()
}

func (s *QUICServer) Close() error {
	return s.ln.Close()
}

func (s *QUICServer) serve(ctx context.Context) {
	for {
		conn, err := s.ln.Accept(ctx)
		if err != nil {
			return
		}
		go func(c *quic.Conn) {
			for {
				st, err := c.AcceptStream(ctx)
				if err != nil {
					return
				}
				go func(st *quic.Stream) {
					defer st.Close()
					_ = ServeSegmentStream(st, s.store)
				}(st)
			}
		}(conn)
	}
}

// DialQUIC opens a QUIC connection to addr (InsecureSkipVerify because every
// fetched segment is content-verified via BLAKE3-256).
func DialQUIC(ctx context.Context, addr string) (*quic.Conn, error) {
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, err
	}
	raddr, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		udpConn.Close()
		return nil, err
	}
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // content-addressed BLAKE3 verification replaces CA trust
		NextProtos:         []string{quicALPN},
	}
	return quic.Dial(ctx, udpConn, raddr, tlsCfg, &quic.Config{MaxIdleTimeout: 30 * time.Second})
}

// FetchSegmentQUIC fetches and BLAKE3-verifies hash over an existing QUIC connection.
func FetchSegmentQUIC(ctx context.Context, conn *quic.Conn, hash string) ([]byte, error) {
	st, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	if err := WriteSegmentRequest(st, hash); err != nil {
		return nil, err
	}
	// Close the client write half (sends QUIC FIN) so the server releases the stream slot immediately.
	if err := st.Close(); err != nil {
		return nil, err
	}
	return ReadSegmentResponse(st, hash)
}
