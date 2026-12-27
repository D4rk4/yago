package hostrank

const (
	dampingFactor  = 0.85
	iterationCount = 40
)

type AuthorityEvidence struct {
	Score      float64
	Confidence float64
}
