package fmindex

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

func buildSuffixArraySAIS(t []byte) []int32 {
	m := len(t)
	if m == 0 {
		return []int32{}
	}
	if m == 1 {
		return []int32{0}
	}

	n := m + 1
	sa := make([]int32, n)
	saisBytes(t, sa)
	return sa[1:]
}

func byteAt(t []byte, i int) int {
	if i == len(t) {
		return 0
	}
	return int(t[i]) + 1
}

func saisBytes(t []byte, sa []int32) {
	const K = 257
	n := len(t) + 1

	tb := newTypeBits(n)
	tb.setS(n - 1)
	for i := n - 2; i >= 0; i-- {
		c0, c1 := byteAt(t, i), byteAt(t, i+1)
		if c0 < c1 || (c0 == c1 && tb.isS(i+1)) {
			tb.setS(i)
		}
	}

	var freq [K]int32
	freq[0] = 1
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
		initBuckets(false)
		for i := 0; i < n; i++ {
			j := int(sa[i]) - 1
			if j >= 0 && !tb.isS(j) {
				c := byteAt(t, j)
				sa[bkt[c]] = int32(j)
				bkt[c]++
			}
		}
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
		c := byteAt(t, int(pos))
		bkt[c]--
		sa[bkt[c]] = pos
	}
	induce()
}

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
