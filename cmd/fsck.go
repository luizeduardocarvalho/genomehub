package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/luizeduardocarvalho/genomehub/internal/store"
	"github.com/spf13/cobra"
)

var (
	fsckRepair bool
	fsckJSON   bool
)

var fsckCmd = &cobra.Command{
	Use:   "fsck",
	Short: "Verify every local segment against its BLAKE3 hash (and optionally delete corrupt entries)",
	Long: `Scans every content-addressed segment in the local BadgerDB store, recomputes
its BLAKE3 hash, and reports any on-disk corruption.

Returns a non-zero exit code when corruption is detected (unless --repair removes
the corrupted entries so subsequent downloads re-fetch clean copies from peers or
origin), making it suitable for cron jobs and systemd timers.

Examples:
  genomehub fsck
  genomehub fsck --repair
  genomehub fsck --json`,
	RunE: runFsck,
}

func init() {
	fsckCmd.Flags().BoolVar(&fsckRepair, "repair", false, "delete corrupted segments from the local store so they can be re-fetched cleanly")
	fsckCmd.Flags().BoolVar(&fsckJSON, "json", false, "output report as JSON")
	rootCmd.AddCommand(fsckCmd)
}

func runFsck(_ *cobra.Command, _ []string) error {
	s, err := store.Open(storeDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer s.Close()

	rep, err := s.Fsck(fsckRepair)
	if err != nil {
		return fmt.Errorf("fsck: %w", err)
	}

	if fsckJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		fmt.Printf("fsck %s: scanned %d segment(s) (%s)\n", storeDir, rep.Scanned, fmtBytes(rep.Bytes))
		if len(rep.Corrupt) == 0 {
			fmt.Println("  status: OK (0 corrupt segments)")
		} else {
			for _, c := range rep.Corrupt {
				fmt.Printf("  CORRUPT %s (actual=%s, %s)\n", c.ExpectedHash, c.ActualHash, fmtBytes(c.Size))
			}
			if fsckRepair {
				fmt.Printf("  repaired: deleted %d corrupted segment(s)\n", rep.Repaired)
			} else {
				fmt.Printf("  status: FAILED (%d corrupted segment(s) — re-run with --repair to remove)\n", len(rep.Corrupt))
			}
		}
	}

	if len(rep.Corrupt) > 0 && !fsckRepair {
		return fmt.Errorf("store integrity check failed: %d corrupted segment(s) detected", len(rep.Corrupt))
	}
	return nil
}
