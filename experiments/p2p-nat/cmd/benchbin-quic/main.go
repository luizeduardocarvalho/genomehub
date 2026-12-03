package main

import (
	"context"
	"fmt"
	"os"

	p2pnat "github.com/luizeduardocarvalho/genomehub/experiments/p2p-nat"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := p2pnat.StartQUICServer(ctx, map[string][]byte{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer s.Close()
	fmt.Println("quic server:", s.Addr())
}
