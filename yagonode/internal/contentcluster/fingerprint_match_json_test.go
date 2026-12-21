package contentcluster

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestFingerprintMatchFastPathMatchesLegacyDecoder(t *testing.T) {
	for _, item := range []struct {
		name string
		raw  string
		fast bool
	}{
		{"ordinary", `{"url":"https://candidate.example","content_hash":"value","fingerprint":9,"shingles":[0,1,18446744073709551615],"cluster_id":"cluster","canonical_preferred":true,"quality":0.7,"inbound_authority":0.4}`, true},
		{"whitespace", " \n {\"shingles\" : [ 1 , 2 , 3 ] } \t", true},
		{"empty", `{"content_hash":"value","shingles":[]}`, true},
		{"empty with space", `{"shingles":[ ]}`, true},
		{"overflow", `{"shingles":[18446744073709551616]}`, true},
		{"unknown field", `{"other":"value","shingles":[7],"quality":"bad"}`, true},
		{"uppercase values", `{"url":"https://SHINGLES.example/Long","shingles":[3],"cluster_id":"SHINGLE"}`, true},
		{"null", `{"shingles":null}`, false},
		{"suffix key variant", `{"shingles":[1],"Shingles":[]}`, false},
		{"unterminated prefix", `{"url":"a","b":"c "shingles":[1]}`, false},
		{"unterminated suffix", `{"shingles":[1],"url":"a}`, false},
		{"missing", `{"url":"https://candidate.example"}`, false},
		{"null element", `{"shingles":[1,null,3]}`, false},
		{"duplicate field", `{"shingles":[1,2,3],"shingles":[]}`, false},
		{"case variant", `{"SHINGLES":[7,8]}`, false},
		{"escaped field", `{"s` + string(rune(92)) + `u0068ingles":[7,8]}`, false},
		{"duplicate case null", `{"shingles":[1,2],"SHINGLES":null}`, false},
		{"unicode fold", `{"shingles":[1],"ſhingles":null}`, false},
		{"nested", `{"other":{"shingles":[]},"shingles":[2]}`, false},
		{"negative", `{"shingles":[-1]}`, false},
		{"fraction", `{"shingles":[1.0]}`, false},
		{"exponent", `{"shingles":[1e2]}`, false},
		{"string element", `{"shingles":["1"]}`, false},
		{"array element", `{"shingles":[[1]]}`, false},
		{"object field", `{"shingles":{}}`, false},
		{"leading zero", `{"shingles":[01]}`, false},
		{"leading comma", `{"shingles":[,1]}`, false},
		{"trailing comma", `{"shingles":[1,]}`, false},
		{"missing comma", `{"shingles":[1 2]}`, false},
		{"invalid hash", `{"content_hash":7,"shingles":[1]}`, false},
		{"truncated", `{"shingles":[1`, false},
		{"trailing data", `{"shingles":[1]}x`, false},
		{"nonobject", `[1]`, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			var got fingerprintMatch
			fast := decodeFingerprint([]byte(item.raw), &got)
			if fast != item.fast {
				t.Fatalf("fast path = %t, want %t", fast, item.fast)
			}
			assertFingerprintMatchEqualsLegacy(t, []byte(item.raw))
		})
	}
}

func TestFingerprintRecordFastPathAcceptsUppercaseValues(t *testing.T) {
	raw := []byte(`{"url":"https://SHINGLES.example/Long","shingles":[3],"cluster_id":"SHINGLE"}`)
	var got, want fingerprintRecord
	if !decodeFingerprint(raw, &got) {
		t.Fatal("uppercase string values missed the fast path")
	}
	if err := json.Unmarshal(raw, &want); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fast read = %+v, legacy = %+v, %v", got, want, err)
	}
	if decodeFingerprint([]byte(`{"shingles":[1],"sHiNgLeS":null}`), &got) {
		t.Fatal("a folded duplicate key took the fast path")
	}
}

func TestFingerprintMatchMutationsMatchLegacyDecoder(t *testing.T) {
	random := &syntheticSequence{state: 7}
	base := []byte(
		`{"url":"https://candidate.example","content_hash":"value","fingerprint":9,"shingles":[0,1,18446744073709551615],"cluster_id":"cluster","canonical_preferred":true,"quality":0.7,"inbound_authority":0.4}`,
	)
	alphabet := []byte("{}[],:\\\"0123456789-+.enulltruefalsSHINGLES ")
	for iteration := 0; iteration < 3000; iteration++ {
		raw := append([]byte(nil), base...)
		for change := 0; change < 1+random.nextBelow(3); change++ {
			raw[random.nextBelow(len(raw))] = alphabet[random.nextBelow(len(alphabet))]
		}
		assertFingerprintMatchEqualsLegacy(t, raw)
	}
}

func assertFingerprintMatchEqualsLegacy(t *testing.T, raw []byte) {
	t.Helper()
	var want, got fingerprintMatch
	wantErr := json.Unmarshal(raw, &want)
	var gotErr error
	if !decodeFingerprint(raw, &got) {
		gotErr = json.Unmarshal(raw, &got)
	}
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || got != want {
		t.Fatalf("input %q: read %+v, %v; legacy %+v, %v", raw, got, gotErr, want, wantErr)
	}
}

func TestFingerprintMatchFastPathDoesNotScaleWithShingles(t *testing.T) {
	small, large := storedFingerprintWithShingles(t, 4), storedFingerprintWithShingles(t, 4096)
	allocations := func(raw []byte) float64 {
		return testing.AllocsPerRun(20, func() {
			var match fingerprintMatch
			if !decodeFingerprint(raw, &match) || !bool(match.HasShingles) {
				t.Fatalf("stored fingerprint missed the fast path: %+v", match)
			}
		})
	}
	if allocations(large) > allocations(small) {
		t.Fatalf("4096 shingles allocated %.0f times, 4 shingles %.0f times",
			allocations(large), allocations(small))
	}
}

func BenchmarkFingerprintMatchDecode(b *testing.B) {
	raw := storedFingerprintWithShingles(b, defaultMaximumShingles)
	b.Run("fast", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var match fingerprintMatch
			if !decodeFingerprint(raw, &match) {
				b.Fatal("stored fingerprint missed the fast path")
			}
		}
	})
	b.Run("legacy", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var match fingerprintMatch
			if err := json.Unmarshal(raw, &match); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func storedFingerprintWithShingles(tb testing.TB, count int) []byte {
	tb.Helper()
	shingles := make([]uint64, count)
	for position := range shingles {
		shingles[position] = uint64(position) * 11400714819323198485
	}
	raw, err := json.Marshal(fingerprintRecord{
		URL:              "https://candidate.example/path",
		ContentHash:      "9f2c1e8b",
		Fingerprint:      7,
		Shingles:         shingles,
		ClusterID:        "content-9f2c1e8b",
		Quality:          0.5,
		InboundAuthority: 0.25,
	})
	if err != nil {
		tb.Fatal(err)
	}

	return raw
}
