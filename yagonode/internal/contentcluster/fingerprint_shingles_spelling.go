package contentcluster

import "bytes"

func quotedShinglesSpelling(part []byte) bool {
	shingles := fingerprintShinglesKey[1 : len(fingerprintShinglesKey)-1]
	for rest := part; ; {
		opening := bytes.IndexByte(rest, '"')
		if opening < 0 {
			return false
		}
		closing := bytes.IndexByte(rest[opening+1:], '"')
		if closing < 0 {
			return true
		}
		if bytes.EqualFold(rest[opening+1:opening+1+closing], shingles) {
			return true
		}
		rest = rest[opening+closing+2:]
	}
}
