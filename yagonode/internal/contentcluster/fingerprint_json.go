package contentcluster

import (
	"bytes"
	"encoding/json"
	"strconv"
)

const fingerprintJSONBytes = defaultMaximumShingles * (len("18446744073709551615") + len(","))

var fingerprintShinglesKey = []byte(`"shingles"`)

type fingerprintJSONShape struct {
	*fingerprintRecord
	Shingles json.RawMessage `json:"shingles"`
}

func decodeFingerprint(raw []byte, shape any) bool {
	if record, ok := shape.(*fingerprintRecord); ok {
		return decodeFingerprintFast(raw, record)
	}
	match, ok := shape.(*fingerprintMatch)

	return ok && decodeFingerprintMatchFast(raw, match)
}

func decodeFingerprintFast(raw []byte, record *fingerprintRecord) bool {
	if len(raw) > fingerprintJSONBytes {
		return false
	}
	start, end, ok := locateFingerprintShingles(raw)
	if !ok {
		return false
	}
	shingles, ok := decodeShingleArray(raw[start:end])
	if !ok {
		return false
	}
	var decoded fingerprintRecord
	shape := fingerprintJSONShape{fingerprintRecord: &decoded}
	if !decodeWithoutShingles(raw, start, end, &shape, &shape.Shingles) {
		return false
	}
	decoded.Shingles = shingles
	*record = decoded

	return true
}

func locateFingerprintShingles(raw []byte) (int, int, bool) {
	key := bytes.Index(raw, fingerprintShinglesKey)
	if key < 0 {
		return 0, 0, false
	}
	colon := key + len(fingerprintShinglesKey)
	for colon < len(raw) && jsonWhitespace(raw[colon]) {
		colon++
	}
	if colon == len(raw) || raw[colon] != ':' {
		return 0, 0, false
	}
	opening := bytes.IndexByte(raw[:key], '{')
	if opening < 0 || bytes.IndexAny(raw[:key], "{}[]") != opening ||
		bytes.LastIndexAny(raw[:key], "{}[]") != opening {
		return 0, 0, false
	}
	start := colon + 1
	for start < len(raw) && jsonWhitespace(raw[start]) {
		start++
	}
	if start == len(raw) || raw[start] != '[' {
		return 0, 0, false
	}
	end := bytes.IndexByte(raw[start:], ']')
	if end < 0 {
		return 0, 0, false
	}
	end += start + 1

	return start, end, uniqueShinglesKey(raw[:key], raw[end:])
}

func decodeWithoutShingles(
	raw []byte,
	start, end int,
	shape any,
	shingles *json.RawMessage,
) bool {
	withoutShingles := make([]byte, 0, len(raw)-(end-start)+3)
	withoutShingles = append(withoutShingles, raw[:start]...)
	withoutShingles = append(withoutShingles, '[', '0', ']')
	withoutShingles = append(withoutShingles, raw[end:]...)

	return json.Unmarshal(withoutShingles, shape) == nil &&
		bytes.Equal(*shingles, []byte("[0]"))
}

func uniqueShinglesKey(prefix, suffix []byte) bool {
	for _, part := range [][]byte{prefix, suffix} {
		if bytes.IndexByte(part, '\\') >= 0 || quotedShinglesSpelling(part) {
			return false
		}
	}

	return true
}

func decodeShingleArray(raw []byte) ([]uint64, bool) {
	values := make([]uint64, 0, min(bytes.Count(raw, []byte{','})+1, defaultMaximumShingles))
	position := 1
	for {
		for position < len(raw)-1 && jsonWhitespace(raw[position]) {
			position++
		}
		if position == len(raw)-1 {
			if len(values) != 0 {
				return nil, false
			}
			return values[:0:0], true
		}
		value, end, ok := decodeShingleValue(raw, position)
		if !ok {
			return nil, false
		}
		position = end
		values = append(values, value)
		for position < len(raw)-1 && jsonWhitespace(raw[position]) {
			position++
		}
		if position == len(raw)-1 {
			return values, true
		}
		if raw[position] != ',' {
			return nil, false
		}
		position++
	}
}

func decodeShingleValue(raw []byte, start int) (uint64, int, bool) {
	end := start
	for end < len(raw)-1 && raw[end] >= '0' && raw[end] <= '9' {
		end++
	}
	if start == end || end-start > 1 && raw[start] == '0' {
		return 0, end, false
	}
	value, err := strconv.ParseUint(string(raw[start:end]), 10, 64)

	return value, end, err == nil
}

func jsonWhitespace(value byte) bool {
	return value == ' ' || value == '\n' || value == '\r' || value == '\t'
}
