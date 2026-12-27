package searchcore

type ResultAvailability struct {
	Materialized    int
	Exhausted       bool
	TotalLowerBound bool
}
