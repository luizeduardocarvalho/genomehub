package aligner

type ExactMatch struct {
	TargetStart int
	TargetEnd   int
	QueryStart  int
	QueryEnd    int
}

func (m ExactMatch) Len() int { return m.TargetEnd - m.TargetStart }

type Aligner interface {
	FindMEMs(target, query []byte, minLen int) ([]ExactMatch, error)
}
