package fmindex

import (
	"sort"

	"github.com/luizeduardocarvalho/genomehub/internal/aligner"
)

func buildSuffixArray(t []byte) []int32 {
	return buildSuffixArraySAIS(t)
}

func buildBWT(t []byte, sa []int32) []byte {
	bwt := make([]byte, len(t))
	for i, s := range sa {
		if s == 0 {
			bwt[i] = t[len(t)-1]
		} else {
			bwt[i] = t[s-1]
		}
	}
	return bwt
}

const occSampleRate = 128

type fmIndex struct {
	C          [256]int32
	occSamples [][256]int32
	bwt        []byte
	sa         []int32
	n          int
}

func buildIndex(t []byte) *fmIndex {
	sa := buildSuffixArray(t)
	bwt := buildBWT(t, sa)
	n := len(t)
	idx := &fmIndex{bwt: bwt, sa: sa, n: n}

	var freq [256]int32
	for _, c := range t {
		freq[c]++
	}
	var cum int32
	for c := 0; c < 256; c++ {
		idx.C[c] = cum
		cum += freq[c]
	}

	nS := n/occSampleRate + 2
	idx.occSamples = make([][256]int32, nS)
	var running [256]int32
	for i, c := range bwt {
		if i%occSampleRate == 0 {
			idx.occSamples[i/occSampleRate] = running
		}
		running[c]++
	}
	idx.occSamples[nS-1] = running
	return idx
}

func (idx *fmIndex) occ(c byte, pos int) int32 {
	if pos <= 0 {
		return 0
	}
	k := (pos - 1) / occSampleRate
	cnt := idx.occSamples[k][c]
	for i := k * occSampleRate; i < pos; i++ {
		if idx.bwt[i] == c {
			cnt++
		}
	}
	return cnt
}

func (idx *fmIndex) backwardSearch(p []byte) (lo, hi int) {
	lo, hi = 0, idx.n
	for i := len(p) - 1; i >= 0 && lo < hi; i-- {
		c := p[i]
		lo = int(idx.C[c]) + int(idx.occ(c, lo))
		hi = int(idx.C[c]) + int(idx.occ(c, hi))
	}
	return
}

const (
	endOfText            byte = 0x00
	targetQuerySeparator byte = 0x01
)

type Finder struct {
	idx        *fmIndex
	text       []byte
	targetLen  int
	queryLen   int
	targetRows []int32
}

func New(target, query []byte) *Finder {
	tLen, qLen := len(target), len(query)
	text := make([]byte, tLen+1+qLen+1)
	copy(text, target)
	text[tLen] = targetQuerySeparator
	copy(text[tLen+1:], query)
	text[tLen+1+qLen] = endOfText

	idx := buildIndex(text)

	targetRows := make([]int32, 0, tLen)
	for row, pos := range idx.sa {
		if int(pos) < tLen {
			targetRows = append(targetRows, int32(row))
		}
	}

	return &Finder{
		idx:        idx,
		text:       text,
		targetLen:  tLen,
		queryLen:   qLen,
		targetRows: targetRows,
	}
}

func (f *Finder) hasTargetHit(lo, hi int) bool {
	i := sort.Search(len(f.targetRows), func(i int) bool {
		return int(f.targetRows[i]) >= lo
	})
	return i < len(f.targetRows) && int(f.targetRows[i]) < hi
}

func (f *Finder) FindMEMs(minLen int) []aligner.ExactMatch {
	tLen := f.targetLen
	qLen := f.queryLen
	qOff := tLen + 1

	type cand struct{ tp, qp, l int }
	var cands []cand

	emitMaximal := func(lo, hi, j, r int) {
		if r < minLen {
			return
		}
		for row := lo; row < hi; row++ {
			tp := int(f.idx.sa[row])
			if tp < 0 || tp+r > tLen {
				continue
			}
			if j > 0 && tp > 0 && f.text[tp-1] == f.text[qOff+j-1] {
				continue
			}
			if j+r < qLen && tp+r < tLen && f.text[tp+r] == f.text[qOff+j+r] {
				continue
			}
			cands = append(cands, cand{tp, j, r})
		}
	}

	for j := 0; j < qLen; j++ {
		var prevLo, prevHi int
		prevLen := 0

		for r := 1; j+r <= qLen; r++ {
			last := f.text[qOff+j+r-1]
			if last == endOfText || last == targetQuerySeparator {
				break
			}

			slo, shi := f.idx.backwardSearch(f.text[qOff+j : qOff+j+r])
			if slo >= shi || !f.hasTargetHit(slo, shi) {
				break
			}

			if prevLen >= minLen && (shi-slo) < (prevHi-prevLo) {
				emitMaximal(prevLo, prevHi, j, prevLen)
			}
			prevLo, prevHi = slo, shi
			prevLen = r
		}

		if prevLen >= minLen {
			emitMaximal(prevLo, prevHi, j, prevLen)
		}
	}

	type k3 [3]int
	seen := make(map[k3]bool, len(cands))
	matches := make([]aligner.ExactMatch, 0, len(cands))
	for _, c := range cands {
		if seen[k3{c.tp, c.qp, c.l}] {
			continue
		}
		seen[k3{c.tp, c.qp, c.l}] = true
		matches = append(matches, aligner.ExactMatch{
			TargetStart: c.tp,
			TargetEnd:   c.tp + c.l,
			QueryStart:  c.qp,
			QueryEnd:    c.qp + c.l,
		})
	}

	matches = filterMaximal(matches)

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].TargetStart != matches[j].TargetStart {
			return matches[i].TargetStart < matches[j].TargetStart
		}
		return matches[i].QueryStart < matches[j].QueryStart
	})
	return matches
}

func filterMaximal(matches []aligner.ExactMatch) []aligner.ExactMatch {
	n := len(matches)
	if n == 0 {
		return nil
	}
	dominated := make([]bool, n)
	for i := 0; i < n; i++ {
		if dominated[i] {
			continue
		}
		m := matches[i]
		for j := 0; j < n; j++ {
			if i == j || dominated[i] {
				continue
			}
			o := matches[j]
			if o.TargetStart <= m.TargetStart && o.TargetEnd >= m.TargetEnd &&
				o.QueryStart <= m.QueryStart && o.QueryEnd >= m.QueryEnd &&
				o.Len() > m.Len() {
				dominated[i] = true
			}
		}
	}
	out := matches[:0]
	for i, m := range matches {
		if !dominated[i] {
			out = append(out, m)
		}
	}
	return out
}

type NativeFinder struct{}

func (NativeFinder) FindMEMs(target, query []byte, minLen int) ([]aligner.ExactMatch, error) {
	return New(target, query).FindMEMs(minLen), nil
}
