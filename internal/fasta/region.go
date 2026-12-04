package fasta

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Region struct {
	Chrom string
	Start int
	End   int
	Label string
}

func (r Region) Resolve(chromLen int) (start, end int, err error) {
	if chromLen < 0 {
		return 0, 0, fmt.Errorf("invalid chromosome length %d for %s", chromLen, r.Chrom)
	}
	start = r.Start
	end = r.End
	if end < 0 {
		end = chromLen
	}
	if start < 0 || start >= chromLen {
		return 0, 0, fmt.Errorf("region %s:%d-%d start out of bounds (chromosome length %d)", r.Chrom, start+1, end, chromLen)
	}
	if end <= start || end > chromLen {
		return 0, 0, fmt.Errorf("region %s:%d-%d end out of bounds (chromosome length %d)", r.Chrom, start+1, end, chromLen)
	}
	return start, end, nil
}

func (r Region) Header(start, end int) string {
	if r.Label != "" {
		return r.Label
	}
	return fmt.Sprintf("%s:%d-%d", r.Chrom, start+1, end)
}

func ParseRegion(spec string) (Region, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return Region{}, fmt.Errorf("empty region specification")
	}
	colon := strings.LastIndexByte(s, ':')
	if colon < 0 {
		return Region{Chrom: s, Start: 0, End: -1}, nil
	}
	chrom := strings.TrimSpace(s[:colon])
	coords := strings.TrimSpace(s[colon+1:])
	if chrom == "" {
		return Region{}, fmt.Errorf("region %q missing chromosome name", spec)
	}
	if coords == "" {
		return Region{Chrom: chrom, Start: 0, End: -1}, nil
	}

	cleanNum := func(raw string) (int, error) {
		raw = strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
		v, err := strconv.Atoi(raw)
		if err != nil {
			return 0, err
		}
		return v, nil
	}

	if dash := strings.IndexByte(coords, '-'); dash >= 0 {
		startStr := strings.TrimSpace(coords[:dash])
		endStr := strings.TrimSpace(coords[dash+1:])
		if strings.ContainsRune(endStr, '-') {
			return Region{}, fmt.Errorf("invalid region %q: multiple '-' separators", spec)
		}
		start1, err := cleanNum(startStr)
		if err != nil || start1 < 1 {
			return Region{}, fmt.Errorf("invalid start coordinate in region %q (expected 1-based integer >= 1)", spec)
		}
		if endStr == "" {
			return Region{Chrom: chrom, Start: start1 - 1, End: -1}, nil
		}
		end1, err := cleanNum(endStr)
		if err != nil || end1 < start1 {
			return Region{}, fmt.Errorf("invalid end coordinate in region %q (expected integer >= %d)", spec, start1)
		}
		return Region{Chrom: chrom, Start: start1 - 1, End: end1}, nil
	}

	pos1, err := cleanNum(coords)
	if err != nil || pos1 < 1 {
		return Region{}, fmt.Errorf("invalid coordinate in region %q (expected 1-based integer >= 1)", spec)
	}
	return Region{Chrom: chrom, Start: pos1 - 1, End: pos1}, nil
}

func ReadBED(path string) ([]Region, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var regions []Region
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") ||
			strings.HasPrefix(line, "track ") || line == "track" ||
			strings.HasPrefix(line, "browser ") || line == "browser" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return nil, fmt.Errorf("%s:%d: expected at least 3 BED columns, got %d", path, lineNo, len(fields))
		}
		start, err := strconv.Atoi(fields[1])
		if err != nil || start < 0 {
			return nil, fmt.Errorf("%s:%d: invalid BED chromStart %q", path, lineNo, fields[1])
		}
		end, err := strconv.Atoi(fields[2])
		if err != nil || end <= start {
			return nil, fmt.Errorf("%s:%d: invalid BED chromEnd %q (must be > %d)", path, lineNo, fields[2], start)
		}
		label := ""
		if len(fields) >= 4 && fields[3] != "." {
			label = fields[3]
		}
		regions = append(regions, Region{
			Chrom: fields[0],
			Start: start,
			End:   end,
			Label: label,
		})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(regions) == 0 {
		return nil, fmt.Errorf("BED file %q contained no intervals", path)
	}
	return regions, nil
}

func OverlappingSegments(segLengths []int, start, end int) (firstIdx, lastIdx, sliceStart, sliceEnd int, err error) {
	total := 0
	for i, n := range segLengths {
		if n < 0 {
			return 0, 0, 0, 0, fmt.Errorf("segment %d has negative length %d", i, n)
		}
		total += n
	}
	if end < 0 {
		end = total
	}
	if start < 0 || end <= start || end > total {
		return 0, 0, 0, 0, fmt.Errorf("interval [%d, %d) out of bounds for length %d", start, end, total)
	}

	firstIdx = -1
	lastIdx = -1
	firstOffset := 0
	pos := 0
	for i, n := range segLengths {
		segStart := pos
		segEnd := pos + n
		if segEnd > start && segStart < end {
			if firstIdx == -1 {
				firstIdx = i
				firstOffset = segStart
			}
			lastIdx = i
		}
		pos = segEnd
	}
	if firstIdx < 0 {
		return 0, 0, 0, 0, fmt.Errorf("no segments overlap interval [%d, %d)", start, end)
	}
	sliceStart = start - firstOffset
	sliceEnd = sliceStart + (end - start)
	return firstIdx, lastIdx, sliceStart, sliceEnd, nil
}
