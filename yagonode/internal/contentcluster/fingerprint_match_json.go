package contentcluster

import "encoding/json"

type fingerprintMatchJSONShape struct {
	*fingerprintMatch
	Shingles json.RawMessage `json:"shingles"`
}

func decodeFingerprintMatchFast(raw []byte, match *fingerprintMatch) bool {
	start, end, ok := locateFingerprintShingles(raw)
	if !ok {
		return false
	}
	present, ok := shingleArrayPresence(raw[start:end])
	if !ok {
		return false
	}
	var decoded fingerprintMatch
	shape := fingerprintMatchJSONShape{fingerprintMatch: &decoded}
	if !decodeWithoutShingles(raw, start, end, &shape, &shape.Shingles) {
		return false
	}
	decoded.HasShingles = shinglePresence(present)
	*match = decoded

	return true
}

func shingleArrayPresence(array []byte) (bool, bool) {
	values := 0
	expectingValue := true
	for position := 1; position < len(array)-1; {
		character := array[position]
		switch {
		case jsonWhitespace(character):
			position++
		case expectingValue && jsonDigit(character):
			end := position + 1
			for end < len(array)-1 && jsonDigit(array[end]) {
				end++
			}
			if character == '0' && end-position > 1 {
				return false, false
			}
			values++
			expectingValue = false
			position = end
		case !expectingValue && character == ',':
			expectingValue = true
			position++
		default:
			return false, false
		}
	}

	return values > 0, values == 0 || !expectingValue
}

func jsonDigit(value byte) bool {
	return value >= '0' && value <= '9'
}
