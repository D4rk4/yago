package contentcluster

import (
	"bytes"
	"encoding/json"
	"math/bits"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestFingerprintJSONReadMatchesLegacyDecoder(t *testing.T) {
	for _, item := range []struct {
		name string
		raw  string
	}{
		{"ordinary", `{"url":"https://candidate.example","content_hash":"value","fingerprint":9,"shingles":[0,1,18446744073709551615],"cluster_id":"cluster","canonical_preferred":true,"quality":0.7,"inbound_authority":0.4}`},
		{"whitespace", " \n {\"shingles\" : [ 1 , 2 , 3 ] } \t"},
		{"null", `{"shingles":null}`},
		{"empty", `{"shingles":[]}`},
		{"missing", `{"url":"https://candidate.example"}`},
		{"null element", `{"shingles":[1,null,3]}`},
		{"duplicate field", `{"shingles":[1,2,3],"shingles":[null,4]}`},
		{"duplicate null", `{"shingles":[1,2],"shingles":null}`},
		{"case variant", `{"SHINGLES":[7,8]}`},
		{"escaped field", `{"s` + string(rune(92)) + `u0068ingles":[7,8]}`},
		{"duplicate case null", `{"shingles":[1,2],"SHINGLES":null}`},
		{"duplicate case number", `{"shingles":[1,2],"SHINGLES":5}`},
		{"duplicate escaped null", `{"shingles":[1,2],"s` + string(rune(92)) + `u0068ingles":null}`},
		{"nested and top-level number", `{"other":{"shingles":[4]},"SHINGLES":0}`},
		{"nested and top-level marker", `{"other":{"shingles":[4]},"SHINGLES":[0]}`},
		{"unicode fold marker", `{"other":{"shingles":[4]},"ſhingles":[0]}`},
		{"unknown field", `{"other":{"shingles":[4]},"shingles":[7]}`},
		{"string mention", `{"url":"shingles\":[1]","shingles":[7]}`},
		{"negative", `{"shingles":[-1]}`},
		{"overflow", `{"shingles":[18446744073709551616]}`},
		{"fraction", `{"shingles":[1.0]}`},
		{"exponent", `{"shingles":[1e2]}`},
		{"string element", `{"shingles":["1"]}`},
		{"boolean element", `{"shingles":[true]}`},
		{"array element", `{"shingles":[[1]]}`},
		{"object element", `{"shingles":[{}]}`},
		{"object field", `{"shingles":{}}`},
		{"invalid field", `{"shingles":[1],"quality":"bad"}`},
		{"prior invalid field", `{"quality":"bad","shingles":[-1]}`},
		{"invalid syntax", `{"shingles":[1,]}`},
		{"leading zero", `{"shingles":[01]}`},
		{"truncated", `{"shingles":[1`},
		{"trailing data", `{"shingles":[1]}x`},
		{"nonobject", `[1]`},
	} {
		t.Run(item.name, func(t *testing.T) {
			assertLegacyFingerprintRead(t, []byte(item.raw))
		})
	}
}

func assertLegacyFingerprintRead(t *testing.T, raw []byte) {
	t.Helper()
	var want fingerprintRecord
	wantErr := json.Unmarshal(raw, &want)
	index, engine := openFaultIndex(t, Limits{})
	key := vault.Key("https://candidate.example")
	engine.putRaw(fingerprintBucketName, key, raw)
	updates := engine.updates
	var got fingerprintRecord
	var found bool
	gotErr := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		var err error
		got, found, err = index.fingerprints.Get(tx, key)
		return err
	})
	if (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("read error = %v, legacy error = %v", gotErr, wantErr)
	}
	if wantErr != nil {
		if !strings.HasSuffix(gotErr.Error(), wantErr.Error()) {
			t.Fatalf("read error = %v, legacy error = %v", gotErr, wantErr)
		}
		return
	}
	if !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("read = %+v, found %t; legacy = %+v", got, found, want)
	}
	if engine.updates != updates ||
		string(engine.buckets[fingerprintBucketName][string(key)]) != string(raw) {
		t.Fatal("read changed stored fingerprint")
	}
}

func TestFingerprintJSONMutationsMatchLegacyDecoder(t *testing.T) {
	random := &syntheticSequence{state: 42}
	base := []byte(
		`{"url":"https://candidate.example","content_hash":"value","fingerprint":9,"shingles":[0,1,18446744073709551615],"cluster_id":"cluster","canonical_preferred":true,"quality":0.7,"inbound_authority":0.4}`,
	)
	alphabet := []byte("{}[],:\\\"0123456789-+.enulltruefalsSHINGLES ")
	for iteration := 0; iteration < 3000; iteration++ {
		raw := append([]byte(nil), base...)
		for change := 0; change < 1+random.nextBelow(3); change++ {
			position := random.nextBelow(len(raw))
			raw[position] = alphabet[random.nextBelow(len(alphabet))]
		}
		var want, got fingerprintRecord
		wantErr := json.Unmarshal(raw, &want)
		var gotErr error
		if !decodeFingerprint(raw, &got) {
			gotErr = json.Unmarshal(raw, &got)
		}
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("input %q: error = %v, legacy error = %v", raw, gotErr, wantErr)
		}
		if wantErr != nil {
			if gotErr.Error() != wantErr.Error() {
				t.Fatalf("input %q: error = %v, legacy error = %v", raw, gotErr, wantErr)
			}
		} else if !reflect.DeepEqual(got, want) {
			t.Fatalf("input %q: read = %+v, legacy = %+v", raw, got, want)
		}
	}
}

func TestFingerprintJSONMalformedArrayLimitsAllocation(t *testing.T) {
	const prefix = `{"shingles":[`
	const suffix = `]}`
	raw := []byte(
		prefix + strings.Repeat(",", fingerprintJSONBytes-len(prefix)-len(suffix)) + suffix,
	)
	var record fingerprintRecord
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fast := decodeFingerprintFast(raw, &record)
	runtime.ReadMemStats(&after)
	if fast || !reflect.DeepEqual(record, fingerprintRecord{}) {
		t.Fatalf(
			"malformed fingerprint accepted or changed output: fast %t, record %+v",
			fast,
			record,
		)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<18 {
		t.Fatalf("malformed fingerprint allocated %d bytes", allocated)
	}
	if err := json.Unmarshal(raw, &record); err == nil {
		t.Fatal("legacy decoder accepted malformed fingerprint")
	}
}

func TestFingerprintJSONOversizedMalformedRecordsUseFallback(t *testing.T) {
	for _, item := range []struct {
		name string
		raw  []byte
	}{
		{"trailing comma", []byte(`{"shingles":[` + strings.Repeat("0,", 1<<20) + `]}`)},
		{"long number", []byte(`{"shingles":[` + strings.Repeat("1", 1<<20) + `,]}`)},
		{"trailing suffix", []byte(`{"shingles":[0]}` + strings.Repeat(" ", 1<<20) + `x`)},
	} {
		t.Run(item.name, func(t *testing.T) {
			assertOversizedMalformedFingerprint(t, item.raw)
		})
	}
}

func assertOversizedMalformedFingerprint(t *testing.T, raw []byte) {
	t.Helper()
	var got fingerprintRecord
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fast := decodeFingerprintFast(raw, &got)
	var gotErr error
	if !fast {
		gotErr = json.Unmarshal(raw, &got)
	}
	runtime.ReadMemStats(&after)
	if fast || gotErr == nil || !reflect.DeepEqual(got, fingerprintRecord{}) {
		t.Fatalf("malformed read: fast %t, error %v, record %+v", fast, gotErr, got)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("malformed fingerprint allocated %d bytes", allocated)
	}
}

func TestFingerprintJSONRecordSizeBoundary(t *testing.T) {
	const bound = 86016
	raw := []byte(`{"shingles":[`)
	suffix := []byte(`]}`)
	values := bytes.Repeat([]byte("0,"), defaultMaximumShingles-1)
	raw = append(raw, values...)
	raw = append(raw, '1')
	raw = append(raw, bytes.Repeat([]byte(" "), bound-len(raw)-len(suffix))...)
	raw = append(raw, suffix...)
	var got, want fingerprintRecord
	if len(raw) != bound || !decodeFingerprintFast(raw, &got) {
		t.Fatalf("fast decoder refused valid %d-byte fingerprint", len(raw))
	}
	if err := json.Unmarshal(raw, &want); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("boundary fingerprint differs from legacy: %v", err)
	}
	tooLarge := append(append([]byte(nil), raw...), ' ')
	got = fingerprintRecord{}
	if decodeFingerprintFast(tooLarge, &got) || !reflect.DeepEqual(got, fingerprintRecord{}) {
		t.Fatal("fast decoder accepted a fingerprint above the byte bound")
	}
	if err := json.Unmarshal(tooLarge, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fallback fingerprint differs from legacy: %v", err)
	}
}

func TestFingerprintJSONLargeArrayMatchesLegacyDecoder(t *testing.T) {
	raw := append([]byte(`{"shingles":[`), bytes.Repeat([]byte("0,"), 200000)...)
	raw = append(raw, []byte(`18446744073709551615]}`)...)
	var got fingerprintRecord
	if decodeFingerprintFast(raw, &got) {
		t.Fatal("fast decoder accepted an oversized fingerprint")
	}
	assertLegacyFingerprintRead(t, raw)
}

func TestStoredFingerprintReadUsesFastDecoder(t *testing.T) {
	index, engine := openFaultIndex(t, Limits{})
	key := vault.Key("https://candidate.example")
	raw := append([]byte(`{"url":"https://candidate.example","shingles":[`),
		bytes.Repeat([]byte("0,"), defaultMaximumShingles-1)...)
	raw = append(raw, []byte(`1]}`)...)
	engine.putRaw(fingerprintBucketName, key, raw)
	var want fingerprintRecord
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		allocations := testing.AllocsPerRun(10, func() {
			got, found, err := index.fingerprints.Get(tx, key)
			if err != nil || !found || !reflect.DeepEqual(got, want) {
				t.Fatalf(
					"read found %t, error %v, matches legacy %t",
					found,
					err,
					reflect.DeepEqual(got, want),
				)
			}
		})
		if allocations > 22 {
			t.Fatalf("stored fingerprint read allocated %.0f times, want at most 22", allocations)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFingerprintJSONWritesRemainLegacyCompatible(t *testing.T) {
	index, engine := openFaultIndex(t, Limits{})
	record := fingerprintRecord{
		URL: "https://stored.example", ContentHash: "hash", Fingerprint: 9,
		Shingles: []uint64{1, 2, 18446744073709551615}, ClusterID: "cluster",
	}
	transition := fingerprintTransition{
		URL: record.URL, Token: "token", Previous: record, PreviousFound: true,
		Current: record, CurrentFound: true,
	}
	if err := index.vault.Update(t.Context(), func(tx *vault.Txn) error {
		if err := index.fingerprints.Put(tx, vault.Key(record.URL), record); err != nil {
			return err
		}
		return index.fingerprints.putTransition(tx, transition)
	}); err != nil {
		t.Fatal(err)
	}
	wantRecord, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	wantTransition, err := json.Marshal(transition)
	if err != nil {
		t.Fatal(err)
	}
	if got := engine.buckets[fingerprintBucketName][record.URL]; string(got) != string(wantRecord) {
		t.Fatalf("record bytes = %s, legacy = %s", got, wantRecord)
	}
	if got := engine.buckets[fingerprintBucketName][string(transitionKey(record.URL))]; string(
		got,
	) != string(
		wantTransition,
	) {
		t.Fatalf("transition bytes = %s, legacy = %s", got, wantTransition)
	}
	updates := engine.updates
	index = reopenFaultIndex(t, engine)
	if err := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		got, found, err := index.fingerprints.Get(tx, vault.Key(record.URL))
		if err != nil {
			return err
		}
		if !found || !reflect.DeepEqual(got, record) {
			t.Fatalf("record = %+v, found %t", got, found)
		}
		projected, found, err := index.projectedFingerprint(tx, record.URL)
		if err != nil {
			return err
		}
		if !found || !reflect.DeepEqual(projected, transition.Current) {
			t.Fatalf("projected = %+v, found %t", projected, found)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if engine.updates != updates {
		t.Fatal("restart or reads rewrote stored fingerprints")
	}
}

func TestCandidateClusterReadRejectsCorruptOtherMembers(t *testing.T) {
	index, engine := openFaultIndex(t, thresholdLimits())
	record := fingerprintRecord{
		URL:         "https://candidate.example",
		ContentHash: "hash",
		ClusterID:   "cluster",
		Shingles:    []uint64{1},
	}
	putRawFingerprint(t, engine, record)
	other := "https://other.example"
	engine.putRaw(
		fingerprintBucketName,
		vault.Key(other),
		[]byte(`{"url":"https://other.example","cluster_id":"cluster","shingles":[-1]}`),
	)
	putRawCluster(t, engine, clusterRecord{ID: "cluster", Members: []string{record.URL, other}})
	if err := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		_, _, err := index.candidate(tx, t.Context(), thresholdQuery(1), record.URL, false)
		return err
	}); err == nil {
		t.Fatal("corrupt cluster member was accepted")
	}
	engine.putRaw(
		fingerprintBucketName,
		vault.Key(other),
		[]byte(`{"url":"https://other.example","cluster_id":"cluster","shingles":[2]}`),
	)
	if err := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		_, eligible, err := index.candidate(tx, t.Context(), thresholdQuery(1), record.URL, false)
		if err == nil && !eligible {
			t.Fatal("valid cluster member was refused")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateDecisionsMatchLegacyJSON(t *testing.T) {
	limits := thresholdLimits()
	index, engine := openFaultIndex(t, limits)
	prepared := thresholdQuery(1, 2)
	prepared.Fingerprint = 7
	candidates := []fingerprintRecord{
		{
			URL:         "https://at.example",
			ContentHash: "at",
			ClusterID:   "at",
			Fingerprint: 5,
			Shingles:    []uint64{1},
		},
		{
			URL:         "https://below.example",
			ContentHash: "below",
			ClusterID:   "below",
			Shingles:    []uint64{3},
		},
		{
			URL:         "https://best.example",
			ContentHash: "best",
			ClusterID:   "best",
			Fingerprint: 7,
			Shingles:    []uint64{1, 2},
		},
	}
	urls, legacy := storeLegacyCandidates(t, engine, candidates)
	var best candidateMatch
	var found bool
	if err := index.vault.View(t.Context(), func(tx *vault.Txn) error {
		for _, record := range legacy {
			want, eligible, err := compareLegacyCandidate(t, index, tx, prepared, record)
			if err != nil {
				return err
			}
			if eligible && (!found || betterCandidate(want, best)) {
				best, found = want, true
			}
		}
		got, gotFound, err := index.bestCandidate(tx, t.Context(), prepared, urls, false)
		if err != nil {
			return err
		}
		if gotFound != found || !reflect.DeepEqual(got, best) {
			t.Fatalf("best = %+v, found %t; legacy = %+v, found %t", got, gotFound, best, found)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !found || best.record.URL != "https://best.example" {
		t.Fatalf("best candidate = %+v, found %t", best, found)
	}
}

func storeLegacyCandidates(
	t *testing.T,
	engine *clusterFaultEngine,
	candidates []fingerprintRecord,
) ([]string, []fingerprintRecord) {
	t.Helper()
	urls := make([]string, 0, len(candidates))
	legacy := make([]fingerprintRecord, 0, len(candidates))
	for _, record := range candidates {
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		var decoded fingerprintRecord
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		legacy = append(legacy, decoded)
		urls = append(urls, record.URL)
		engine.putRaw(fingerprintBucketName, vault.Key(record.URL), raw)
		putRawCluster(t, engine, clusterRecord{ID: record.ClusterID, Members: []string{record.URL}})
	}

	return urls, legacy
}

func compareLegacyCandidate(
	t *testing.T,
	index *Index,
	tx *vault.Txn,
	prepared preparedEvidence,
	record fingerprintRecord,
) (candidateMatch, bool, error) {
	t.Helper()
	got, eligible, err := index.candidate(tx, t.Context(), prepared, record.URL, false)
	if err != nil {
		return candidateMatch{}, false, err
	}
	similarity := boundedJaccard(prepared.Shingles, record.Shingles)
	wantEligible := similarity >= index.limits.MinimumJaccard
	if eligible != wantEligible {
		t.Fatalf("candidate %s eligibility = %t, legacy = %t", record.URL, eligible, wantEligible)
	}
	if !wantEligible {
		return candidateMatch{}, false, nil
	}
	want := candidateMatch{
		record: record, similarity: similarity,
		distance: bits.OnesCount64(prepared.Fingerprint ^ record.Fingerprint),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate %s = %+v, legacy = %+v", record.URL, got, want)
	}

	return want, true, nil
}

func TestFingerprintJSONFastPathAndFallback(t *testing.T) {
	for _, item := range []struct {
		name string
		raw  string
		fast bool
	}{
		{"ordinary", `{"url":"https://candidate.example","shingles":[0,12,18446744073709551615]}`, true},
		{"whitespace", "{\"shingles\" : [ 1 , 2 ] }", true},
		{"empty", `{"shingles":[]}`, true},
		{"null", `{"shingles":null}`, false},
		{"duplicate", `{"shingles":[1],"shingles":[2]}`, false},
		{"nested", `{"other":{"shingles":[1]},"shingles":[2]}`, false},
		{"escaped key", `{"s` + string(rune(92)) + `u0068ingles":[1]}`, false},
		{"case variant", `{"SHINGLES":[1]}`, false},
		{"nested marker", `{"other":{"shingles":[1]},"SHINGLES":[0]}`, false},
		{"duplicate case", `{"shingles":[1],"SHINGLES":null}`, false},
		{"unicode fold", `{"shingles":[1],"ſhingles":null}`, false},
		{"null element", `{"shingles":[null]}`, false},
		{"negative", `{"shingles":[-1]}`, false},
		{"overflow", `{"shingles":[18446744073709551616]}`, false},
		{"fraction", `{"shingles":[1.0]}`, false},
		{"invalid syntax", `{"shingles":[1,]}`, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			var got fingerprintRecord
			fast := decodeFingerprintFast([]byte(item.raw), &got)
			if fast != item.fast {
				t.Fatalf("fast path = %t, want %t", fast, item.fast)
			}
			if fast {
				var want fingerprintRecord
				if err := json.Unmarshal([]byte(item.raw), &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("fast read = %+v, legacy = %+v", got, want)
				}
			}
		})
	}
}
