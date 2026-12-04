package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
)

// defaultStoreWait is how long a command waits for a genome store that another
// genomehub process has open, e.g. parallel pipeline steps sharing one store.
const defaultStoreWait = 10 * time.Minute

func storeWait() time.Duration {
	if v := strings.TrimSpace(os.Getenv("GENOMEHUB_STORE_WAIT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			return d
		}
		fmt.Fprintf(os.Stderr, "warning: ignoring GENOMEHUB_STORE_WAIT=%q (want a duration like 30s or 10m)\n", v)
	}
	return defaultStoreWait
}

// openStore opens a segment store, waiting its turn when another genomehub
// process is using it. One process at a time can open a store, so parallel
// pipeline jobs (Snakemake --cores N, Nextflow) take turns instead of failing.
func openStore(dir string) (*store.Store, error) {
	wait := storeWait()
	s, err := store.OpenWait(dir, wait, func() {
		fmt.Fprintf(os.Stderr, "waiting for the genome store %s: another genomehub process is using it (waiting up to %s; GENOMEHUB_STORE_WAIT changes this)\n", dir, wait)
	})
	if store.IsLocked(err) {
		return nil, fmt.Errorf("the genome store %s is in use by another genomehub process.\n"+
			"  A running `genomehub seed` or `node` keeps its store open: stop it, or use another --store.\n"+
			"  Parallel downloads take turns automatically; raise GENOMEHUB_STORE_WAIT if they need longer than %s", dir, wait)
	}
	return s, err
}
