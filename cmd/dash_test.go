package cmd

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/luizeduardocarvalho/genomehub/internal/httpapi"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func send(m dashModel, msg tea.Msg) dashModel {
	nm, _ := m.Update(msg)
	return nm.(dashModel)
}

func sized() dashModel {
	m := newDashModel("http://node", "http://tracker", "node", time.Second)
	return send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
}

func sampleStatus() httpapi.Status {
	return httpapi.Status{
		UptimeSeconds: 42, SegmentsHeld: 5, Requests: 9, BytesServed: 1000,
		Seeding: []httpapi.Seeding{
			{Assembly: "ATHENA", Organism: "Athena ficticia", Kind: "manifest", Have: 5, Total: 5},
			{Assembly: "ATHENA2", Organism: "Athena ficticia", Kind: "manifest", Have: 3, Total: 5},
		},
		Served:    []httpapi.ServeHit{{Path: "/segments/abc", Assembly: "ATHENA", Bytes: 100, Status: 200, AgoSec: 2}},
		Downloads: []httpapi.DownloadStatus{{Assembly: "ATHENA2", State: "running", Have: 3, Total: 5, Bytes: 200}},
	}
}

func sampleDiscover() []httpapi.DiscoverEntry {
	return []httpapi.DiscoverEntry{
		{RegistryEntry: httpapi.RegistryEntry{Assembly: "ATHENA", Organism: "Athena ficticia", Version: 1, Segments: 5}, Have: 5, Total: 5, Local: true, Sources: 3},
		{RegistryEntry: httpapi.RegistryEntry{Assembly: "ECOLI", Organism: "Escherichia coli", Version: 1, Segments: 1}, Have: 0, Total: 1, Sources: 2},
	}
}

func TestViewLoadsThenRenders(t *testing.T) {
	m := newDashModel("http://node", "", "node", time.Second)
	if !strings.Contains(m.View(), "loading") {
		t.Fatal("zero-size model should show loading")
	}
	m = sized()
	m = send(m, statusMsg{st: sampleStatus()})
	m = send(m, discoverMsg{entries: sampleDiscover()})
	if v := m.View(); !strings.Contains(v, "GenomeHub") {
		t.Fatalf("missing header: %q", v)
	}
}

func TestEveryTabRenders(t *testing.T) {
	m := sized()
	m = send(m, statusMsg{st: sampleStatus()})
	m = send(m, discoverMsg{entries: sampleDiscover()})
	for tabN := tab(0); tabN < numTabs; tabN++ {
		m.active = tabN
		if v := m.View(); strings.TrimSpace(v) == "" {
			t.Fatalf("tab %d rendered empty", tabN)
		}
	}
}

func TestTabSwitchAndJump(t *testing.T) {
	m := sized()
	m = send(m, key("3"))
	if m.active != tabDiscover {
		t.Fatalf("key 3 -> %d want Discover", m.active)
	}
	m = send(m, key("tab"))
	if m.active != tabServing {
		t.Fatalf("tab after Discover -> %d want Serving", m.active)
	}
}

func TestSearchModeRoutesText(t *testing.T) {
	m := sized()
	m = send(m, statusMsg{st: sampleStatus()})
	m = send(m, key("2"))
	m = send(m, key("/"))
	if !m.searching {
		t.Fatal("/ should enter search")
	}
	for _, r := range "ath" {
		m = send(m, key(string(r)))
	}
	if got := m.search.Value(); got != "ath" {
		t.Fatalf("search value = %q want ath", got)
	}
	if n := len(m.filteredSeeding()); n != 2 {
		t.Fatalf("filtered = %d want 2", n)
	}
	m = send(m, key("esc"))
	if m.searching || m.search.Value() != "" {
		t.Fatal("esc should exit + clear search")
	}
}

func TestConfirmGuard(t *testing.T) {
	m := sized()
	m = send(m, discoverMsg{entries: sampleDiscover()})
	m.active = tabDiscover
	m = send(m, key("X"))
	if !strings.HasPrefix(m.confirm, "delete:") {
		t.Fatalf("X should arm delete confirm, got %q", m.confirm)
	}
	m = send(m, key("n"))
	if m.confirm != "" {
		t.Fatal("n should clear pending confirm")
	}
}

func TestDeferredCoverageMerge(t *testing.T) {
	m := sized()
	m = send(m, discoverMsg{entries: []httpapi.DiscoverEntry{
		{RegistryEntry: httpapi.RegistryEntry{Assembly: "CVI0", Segments: 3_000_000}, Total: 3_000_000, CoverageKnown: false},
	}})
	if m.discover[0].CoverageKnown {
		t.Fatal("expected deferred coverage")
	}
	m = send(m, coverageMsg{assembly: "CVI0", have: 1_500_000, total: 3_000_000})
	if !m.discover[0].CoverageKnown || m.discover[0].Have != 1_500_000 {
		t.Fatalf("coverage not merged: %+v", m.discover[0])
	}
	m = send(m, discoverMsg{entries: []httpapi.DiscoverEntry{
		{RegistryEntry: httpapi.RegistryEntry{Assembly: "CVI0", Segments: 3_000_000}, Total: 3_000_000, CoverageKnown: false},
	}})
	if !m.discover[0].CoverageKnown || m.discover[0].Have != 1_500_000 {
		t.Fatalf("cached coverage lost on refresh: %+v", m.discover[0])
	}
}

func TestChromPicker(t *testing.T) {
	m := sized()
	m.flash = "loading chromosomes…"
	m = send(m, chromsMsg{assembly: "ATHENA2", chroms: []httpapi.ChromCoverage{
		{Name: "chr1", Segments: 1, Have: 1},
		{Name: "chr4", Segments: 1, Have: 0},
	}})
	if !m.picking {
		t.Fatal("chromsMsg should open picker")
	}
	if m.flash != "" {
		t.Fatalf("the loading message should clear once the picker opens, got %q", m.flash)
	}
	if m.pickSel["chr1"] || !m.pickSel["chr4"] {
		t.Fatalf("default selection wrong: %+v", m.pickSel)
	}
	m = send(m, key(" "))
	if !m.pickSel["chr1"] {
		t.Fatal("space should toggle chr1 on")
	}
	if v := m.View(); !strings.Contains(v, "Chromosomes") {
		t.Fatalf("picker view missing title: %q", v)
	}
	m = send(m, key("esc"))
	if m.picking {
		t.Fatal("esc should close picker")
	}
}

func TestSeedingColumnsLineUp(t *testing.T) {
	m := sized()
	m.active = tabSeeding
	m.st.Seeding = []httpapi.Seeding{
		{Assembly: "AdV-C", Organism: "Human adenovirus C", Have: 1, Total: 1, Kind: "manifest"},
		{Assembly: "R64-1-1", Organism: "Saccharomyces cerevisiae", Have: 3, Total: 22, Kind: "manifest"},
	}
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	var header int
	rows := 0
	for _, line := range strings.Split(ansi.ReplaceAllString(m.viewSeeding(), ""), "\n") {
		col := func(i int) int { return utf8.RuneCountInString(line[:i]) }
		if i := strings.Index(line, "SPECIES"); i >= 0 && strings.Contains(line, "ROLE") {
			header = col(i)
			continue
		}
		for _, sp := range []string{"Human adenovirus C", "Saccharomyces cerevisiae"} {
			if i := strings.Index(line, sp); i >= 0 {
				rows++
				if c := col(i); c != header {
					i = c
					t.Errorf("%q starts at column %d, header SPECIES at %d:\n%s", sp, i, header, line)
				}
			}
		}
	}
	if header == 0 || rows != 2 {
		t.Fatalf("header at %d, %d species rows found", header, rows)
	}
}

func TestDiscoverColumnsLineUp(t *testing.T) {
	m := sized()
	m.active = tabDiscover
	m.discover = []httpapi.DiscoverEntry{
		{RegistryEntry: httpapi.RegistryEntry{Assembly: "ASM1142v1", Organism: "Aspergillus nidulans", Version: 1}, Have: 0, Total: 34, CoverageKnown: true},
	}
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	var pctHeader, segHeader, pct, seg int
	for _, line := range strings.Split(ansi.ReplaceAllString(m.viewDiscover(), ""), "\n") {
		col := func(i int) int { return utf8.RuneCountInString(line[:i]) }
		if strings.Contains(line, "SEGMENTS") {
			pctHeader, segHeader = col(strings.Index(line, "PCT"))+3, col(strings.Index(line, "SEGMENTS"))
		}
		if i := strings.Index(line, "0/34"); i >= 0 && !strings.Contains(line, "selected") {
			seg, pct = col(i), col(strings.Index(line, "0%"))+2
		}
	}
	if seg != segHeader || pct != pctHeader {
		t.Fatalf("SEGMENTS header at %d, value at %d; PCT header ends at %d, value at %d", segHeader, seg, pctHeader, pct)
	}
}
