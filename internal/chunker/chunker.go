package chunker

import "math/bits"

const (
	DefaultMinSize = 262144  // 256 KiB
	DefaultMaxSize = 1048576 // 1 MiB
)

// Config controls chunk size boundaries.
// Average chunk size targets (MinSize+MaxSize)/2 via the gear hash mask.
type Config struct {
	MinSize int
	MaxSize int
}

// Default returns the standard chunking config.
func Default() Config {
	return Config{MinSize: DefaultMinSize, MaxSize: DefaultMaxSize}
}

// mask derives a top-bit (MSB) mask targeting an average chunk size of
// (MinSize+MaxSize)/2, matching FastCDC's gear-hash shift-left orientation.
func (c Config) mask() uint64 {
	avg := (c.MinSize + c.MaxSize) / 2
	if avg <= 1 {
		return 0
	}
	b := bits.Len(uint(avg)) - 1 // floor(log2(avg))
	if b <= 0 {
		return 0
	}
	if b >= 64 {
		return ^uint64(0)
	}
	return (^uint64(0)) << (64 - b)
}

// gearTable is a fixed, deterministic lookup table for the gear hash,
// populated with SplitMix64 so all 64 bits are uniformly distributed for every
// byte value (including the 4-byte ASCII ACGT DNA alphabet).
var gearTable [256]uint64

func init() {
	state := uint64(0x9e3779b97f4a7c15)
	for i := range gearTable {
		state += 0x9e3779b97f4a7c15
		z := state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		gearTable[i] = z ^ (z >> 31)
	}
}

// Split divides data into variable-size chunks using gear hash content-defined chunking.
// A boundary is cut when the rolling hash matches the mask, guaranteeing chunks stay
// within [MinSize, MaxSize]. Insertions only shift the one or two chunks around them.
func Split(data []byte, cfg Config) [][]byte {
	if len(data) == 0 {
		return nil
	}
	if cfg.MaxSize <= 0 {
		cfg.MaxSize = DefaultMaxSize
	}
	if cfg.MinSize < 0 {
		cfg.MinSize = 0
	}
	if cfg.MinSize > cfg.MaxSize {
		cfg.MinSize = cfg.MaxSize
	}
	mask := cfg.mask()
	var chunks [][]byte
	start := 0
	var h uint64
	for i, b := range data {
		h = (h << 1) + gearTable[b]
		size := i - start + 1
		if size < cfg.MinSize {
			continue
		}
		if size >= cfg.MaxSize || h&mask == 0 {
			chunks = append(chunks, data[start:i+1])
			start = i + 1
			h = 0
		}
	}
	if start < len(data) {
		chunks = append(chunks, data[start:])
	}
	return chunks
}
