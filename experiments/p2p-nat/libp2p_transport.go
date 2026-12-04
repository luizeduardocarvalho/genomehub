package p2pnat

import (
	"context"
	"fmt"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	libp2pquic "github.com/libp2p/go-libp2p/p2p/transport/quic"
	ma "github.com/multiformats/go-multiaddr"
)

func NewLibp2pRelay() (host.Host, error) {
	return libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"),
		libp2p.Transport(libp2pquic.NewTransport),
		libp2p.EnableRelayService(relay.WithInfiniteLimits()),
		libp2p.ForceReachabilityPublic(),
	)
}

func NewLibp2pPeer(store map[string][]byte) (host.Host, error) {
	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/udp/0/quic-v1"),
		libp2p.Transport(libp2pquic.NewTransport),
		libp2p.EnableRelay(),
		libp2p.EnableHolePunching(),
	)
	if err != nil {
		return nil, err
	}
	if store != nil {
		h.SetStreamHandler(protocol.ID(ProtocolID), func(s network.Stream) {
			defer s.Close()
			_ = ServeSegmentStream(s, store)
		})
	}
	return h, nil
}

func ReserveRelay(ctx context.Context, seeder, relayHost host.Host) (ma.Multiaddr, error) {
	relayInfo := peer.AddrInfo{ID: relayHost.ID(), Addrs: relayHost.Addrs()}
	if err := seeder.Connect(ctx, relayInfo); err != nil {
		return nil, fmt.Errorf("connect to relay: %w", err)
	}
	if _, err := client.Reserve(ctx, seeder, relayInfo); err != nil {
		return nil, fmt.Errorf("reserve circuit relay: %w", err)
	}
	relayed, err := ma.NewMultiaddr(fmt.Sprintf("%s/p2p/%s/p2p-circuit/p2p/%s",
		relayHost.Addrs()[0].String(), relayHost.ID(), seeder.ID()))
	if err != nil {
		return nil, err
	}
	return relayed, nil
}

func FetchSegmentLibp2p(ctx context.Context, h host.Host, target peer.ID, hash string) ([]byte, error) {
	s, err := h.NewStream(network.WithAllowLimitedConn(ctx, "genomehub-relay"), target, protocol.ID(ProtocolID))
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := WriteSegmentRequest(s, hash); err != nil {
		return nil, err
	}
	if err := s.CloseWrite(); err != nil {
		return nil, err
	}
	return ReadSegmentResponse(s, hash)
}
