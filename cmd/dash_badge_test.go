package cmd

import (
	"strings"
	"testing"

	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
)

func TestDashVersionUpdateBadges(t *testing.T) {
	m := dashModel{
		width:  120,
		height: 30,
		st: httpapi.Status{
			Seeding: []httpapi.Seeding{
				{Assembly: "TAIR10", Organism: "Arabidopsis thaliana", Version: 1, Kind: "manifest", Have: 10, Total: 10},
			},
		},
		discover: []httpapi.DiscoverEntry{
			{
				RegistryEntry: httpapi.RegistryEntry{
					Assembly: "TAIR10",
					Organism: "Arabidopsis thaliana",
					Version:  2,
					Segments: 10,
					Kind:     "manifest",
				},
				Have:          10,
				Total:         10,
				Local:         true,
				LocalVersion:  1,
				Sources:       2,
				CoverageKnown: true,
			},
		},
	}

	seedingOut := m.viewSeeding()
	if !strings.Contains(seedingOut, "↑v2") {
		t.Fatalf("expected ↑v2 update badge in viewSeeding, got:\n%s", seedingOut)
	}

	discoverOut := m.viewDiscover()
	if !strings.Contains(discoverOut, "↑v2 avail") {
		t.Fatalf("expected ↑v2 avail badge in viewDiscover, got:\n%s", discoverOut)
	}
	if !strings.Contains(discoverOut, "v1 → v2") {
		t.Fatalf("expected upgrade hint v1 → v2 in viewDiscover, got:\n%s", discoverOut)
	}
}
