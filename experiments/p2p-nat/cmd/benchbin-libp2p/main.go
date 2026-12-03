package main

import (
	"fmt"
	"os"

	p2pnat "github.com/luizeduardocarvalho/genomehub/experiments/p2p-nat"
)

func main() {
	h, err := p2pnat.NewLibp2pPeer(map[string][]byte{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer h.Close()
	fmt.Println("libp2p peer:", h.ID())
}
