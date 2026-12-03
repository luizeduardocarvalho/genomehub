package fmindex

// Pure-Go linear-time SA-IS (Suffix Array by Induced Sorting; Nong, Zhang, and
// Chan, 2009) operating in O(n) worst-case time and O(n) space for arbitrary
// byte slices (including embedded 0x00 bytes and highly repetitive DNA).

// bitset stores 1 bit per suffix position (S-type = 1, L-type = 0) using 8x
// less memory than []bool.
type typeBits []byte

func newTypeBits(n int) typeBits {
	return make(typeBits, (n+7)/8)
}

func (b typeBits) isS(i int) bool {
	return (b[i>>3]>>(uint(i)&7))&1 != 0
}

func (b typeBits) setS(i int) {
	b[i>>3] |= 1 << (uint(i) & 7)
}

func (b typeBits) isLMS(i int) bool {
	return i > 0 && b.isS(i) && !b.isS(i-1)
}

// buildSuffixArraySAIS computes the lexicographical suffix array of t in O(n)
// worst-case time and O(n) space. It works for any byte slice t (whether or not
// t ends in a unique sentinel) by treating byte values 0..255 as 1..256 and
// appending a virtual unique minimum sentinel 0 at index len(t).
func buildSuffixArraySAIS(t []byte) []int32 {
	m := len(t)
	if m == 0 {
		return []int32{}
	}
	if m == 1 {
		return []int32{0}
	}

	n := m + 1 // virtual sentinel 0 at index m
	sa := make([]int32, n)
	saisBytes(t, sa)
	// sa[0] is always the virtual empty sentinel suffix at index m.
	return sa[1:]
}

func byteAt(t []byte, i int) int {
	if i == len(t) {
		return 0
	}
	return int(t[i]) + 1
}

// saisBytes runs top-level SA-IS directly on []byte (with virtual sentinel 0 at
// index len(t)) to avoid allocating a 4*n int32 copy of the input sequence.
func saisBytes(t []byte, sa []int32) {
	const K = 257 // 0 (virtual sentinel) + 1..256 (byte values + 1)
	n := len(t) + 1

	// 1. Classify suffixes as S-type (1) or L-type (0).
	tb := newTypeBits(n)
	tb.setS(n - 1)
	for i := n - 2; i >= 0; i-- {
		c0, c1 := byteAt(t, i), byteAt(t, i+1)
		if c0 < c1 || (c0 == c1 && tb.isS(i+1)) {
			tb.setS(i)
		}
	}

	var freq [K]int32
	freq[0] = 1 // virtual sentinel at index n-1
	for _, c := range t {
		freq[int(c)+1]++
	}

	var bkt [K]int32
	initBuckets := func(end bool) {
		var sum int32
		if end {
			for i := 0; i < K; i++ {
				sum += freq[i]
				bkt[i] = sum
			}
		} else {
			for i := 0; i < K; i++ {
				bkt[i] = sum
				sum += freq[i]
			}
		}
	}

	induce := func() {
		// L-type pass (left to right)
		initBuckets(false)
		for i := 0; i < n; i++ {
			j := int(sa[i]) - 1
			if j >= 0 && !tb.isS(j) {
				c := byteAt(t, j)
				sa[bkt[c]] = int32(j)
				bkt[c]++
			}
		}
		// S-type pass (right to left)
		initBuckets(true)
		for i := n - 1; i >= 0; i-- {
			j := int(sa[i]) - 1
			if j >= 0 && tb.isS(j) {
				c := byteAt(t, j)
				bkt[c]--
				sa[bkt[c]] = int32(j)
			}
		}
	}

	// 2. Place all LMS indices at the ends of their buckets and induce sort.
	for i := range sa {
		sa[i] = -1
	}
	initBuckets(true)
	for i := 1; i < n; i++ {
		if tb.isLMS(i) {
			c := byteAt(t, i)
			bkt[c]--
			sa[bkt[c]] = int32(i)
		}
	}
	induce()

	// 3. Compact sorted LMS indices into sa[0..n1-1].
	n1 := 0
	for i := 0; i < n; i++ {
		if tb.isLMS(int(sa[i])) {
			sa[n1] = sa[i]
			n1++
		}
	}
	for i := n1; i < n; i++ {
		sa[i] = -1
	}

	// 4. Name each distinct LMS substring.
	name := 0
	prev := -1
	for i := 0; i < n1; i++ {
		pos := int(sa[i])
		diff := false
		if prev == -1 {
			diff = true
		} else {
			for d := 0; d < n; d++ {
				if byteAt(t, pos+d) != byteAt(t, prev+d) || tb.isS(pos+d) != tb.isS(prev+d) {
					diff = true
					break
				}
				if d > 0 && (tb.isLMS(pos+d) || tb.isLMS(prev+d)) {
					break
				}
			}
		}
		if diff {
			name++
			prev = pos
		}
		sa[n1+pos/2] = int32(name - 1)
	}

	// Compact reduced string s1 into sa[n-n1 : n] in original text order.
	j := n - 1
	for i := n - 1; i >= n1; i-- {
		if sa[i] >= 0 {
			sa[j] = sa[i]
			j--
		}
	}

	// 5. Solve reduced problem recursively if LMS names are not yet unique.
	sa1 := sa[:n1]
	s1 := sa[n-n1:]
	if name < n1 {
		saisInt32(s1, sa1, name)
	} else {
		for i := 0; i < n1; i++ {
			sa1[s1[i]] = int32(i)
		}
	}

	// 6. Map sorted LMS indices back to original positions and run final induce.
	j = 0
	for i := 1; i < n; i++ {
		if tb.isLMS(i) {
			s1[j] = int32(i)
			j++
		}
	}
	for i := 0; i < n1; i++ {
		sa1[i] = s1[sa1[i]]
	}
	for i := n1; i < n; i++ {
		sa[i] = -1
	}
	initBuckets(true)
	for i := n1 - 1; i >= 0; i-- {
		pos := sa[i]
		sa[i] = -1
		c := byteAt(t, int(pos))
		bkt[c]--
		sa[bkt[c]] = pos
	}
	induce()
}

// saisInt32 runs SA-IS on an integer alphabet [0..K) where s[len(s)-1] == 0 is
// the unique minimum sentinel. Writes the sorted suffix array into sa.
func saisInt32(s []int32, sa []int32, K int) {
	n := len(s)
	switch n {
	case 0:
		return
	case 1:
		sa[0] = 0
		return
	case 2:
		sa[0] = 1
		sa[1] = 0
		return
	}

	tb := newTypeBits(n)
	tb.setS(n - 1)
	for i := n - 2; i >= 0; i-- {
		if s[i] < s[i+1] || (s[i] == s[i+1] && tb.isS(i+1)) {
			tb.setS(i)
		}
	}

	freq := make([]int32, K)
	for _, c := range s {
		freq[c]++
	}
	bkt := make([]int32, K)
	initBuckets := func(end bool) {
		var sum int32
		if end {
			for i := 0; i < K; i++ {
				sum += freq[i]
				bkt[i] = sum
			}
		} else {
			for i := 0; i < K; i++ {
				bkt[i] = sum
				sum += freq[i]
			}
		}
	}

	induce := func() {
		initBuckets(false)
		for i := 0; i < n; i++ {
			j := int(sa[i]) - 1
			if j >= 0 && !tb.isS(j) {
				c := s[j]
				sa[bkt[c]] = int32(j)
				bkt[c]++
			}
		}
		initBuckets(true)
		for i := n - 1; i >= 0; i-- {
			j := int(sa[i]) - 1
			if j >= 0 && tb.isS(j) {
				c := s[j]
				bkt[c]--
				sa[bkt[c]] = int32(j)
			}
		}
	}

	for i := range sa {
		sa[i] = -1
	}
	initBuckets(true)
	for i := 1; i < n; i++ {
		if tb.isLMS(i) {
			c := s[i]
			bkt[c]--
			sa[bkt[c]] = int32(i)
		}
	}
	induce()

	n1 := 0
	for i := 0; i < n; i++ {
		if tb.isLMS(int(sa[i])) {
			sa[n1] = sa[i]
			n1++
		}
	}
	for i := n1; i < n; i++ {
		sa[i] = -1
	}

	name := 0
	prev := -1
	for i := 0; i < n1; i++ {
		pos := int(sa[i])
		diff := false
		if prev == -1 {
			diff = true
		} else {
			for d := 0; d < n; d++ {
				if s[pos+d] != s[prev+d] || tb.isS(pos+d) != tb.isS(prev+d) {
					diff = true
					break
				}
				if d > 0 && (tb.isLMS(pos+d) || tb.isLMS(prev+d)) {
					break
				}
			}
		}
		if diff {
			name++
			prev = pos
		}
		sa[n1+pos/2] = int32(name - 1)
	}

	j := n - 1
	for i := n - 1; i >= n1; i-- {
		if sa[i] >= 0 {
			sa[j] = sa[i]
			j--
		}
	}

	sa1 := sa[:n1]
	s1 := sa[n-n1:]
	if name < n1 {
		saisInt32(s1, sa1, name)
	} else {
		for i := 0; i < n1; i++ {
			sa1[s1[i]] = int32(i)
		}
	}

	j = 0
	for i := 1; i < n; i++ {
		if tb.isLMS(i) {
			s1[j] = int32(i)
			j++
		}
	}
	for i := 0; i < n1; i++ {
		sa1[i] = s1[sa1[i]]
	}
	for i := n1; i < n; i++ {
		sa[i] = -1
	}
	initBuckets(true)
	for i := n1 - 1; i >= 0; i-- {
		pos := sa[i]
		sa[i] = -1
		c := s[pos]
		bkt[c]--
		sa[bkt[c]] = pos
	}
	induce()
}
