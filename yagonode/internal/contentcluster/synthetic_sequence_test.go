package contentcluster

type syntheticSequence struct {
	state uint64
}

func (sequence *syntheticSequence) nextValue() uint64 {
	sequence.state += 0x9e3779b97f4a7c15
	value := sequence.state
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}

func (sequence *syntheticSequence) nextBelow(limit int) int {
	return int(sequence.nextValue() % uint64(limit))
}
