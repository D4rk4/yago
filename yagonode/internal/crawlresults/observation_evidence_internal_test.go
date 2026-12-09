package crawlresults

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagomodel"
)

func evidenceBatch() yagocrawlcontract.IngestBatch {
	at := time.Date(2026, 9, 1, 8, 0, 0, 123, time.UTC)
	friendly := true
	return yagocrawlcontract.IngestBatch{
		SourceURL:        "https://example.org/page",
		Provenance:       []byte{0, 1, 255},
		ProfileHandle:    "profile",
		ObservationID:    "observation",
		ObservedAt:       at,
		SourceModifiedAt: at.Add(-time.Hour),
		Document: yagocrawlcontract.DocumentIngest{
			ExtractionGeneration: 2,
			CanonicalURL:         "https://example.org/page",
			NormalizedURL:        "https://example.org/page",
			Title:                "Example title",
			Headings:             []string{"first", "second"},
			ExtractedText:        "Example text",
			RawContentReference:  "raw-reference",
			Language:             "en",
			ContentType:          "text/html",
			FetchStatus:          "200",
			FetchedAt:            at,
			IndexedAt:            at.Add(time.Second),
			PublishedAt:          at.Add(-24 * time.Hour),
			ModifiedAt:           at.Add(-time.Hour),
			FirstSeenAt:          at.Add(-48 * time.Hour),
			ContentChangedAt:     at.Add(-time.Hour),
			DateConfidence:       0.75,
			DateSource:           "header",
			ContentHash:          "content",
			Outlinks:             []string{"https://example.org/a", "https://example.org/b"},
			Inlinks: []yagocrawlcontract.AnchorText{
				{
					URL:           "https://example.org/a",
					Text:          "in",
					NoFollow:      true,
					UserGenerated: true,
					Sponsored:     true,
				},
			},
			OutboundAnchors: []yagocrawlcontract.OutboundAnchor{
				{
					TargetURL:     "https://example.org/b",
					Text:          "out",
					NoFollow:      true,
					UserGenerated: true,
					Sponsored:     true,
				},
			},
			OutboundAnchorEvidenceKnown: true,
			SafetyLabels: yagocrawlcontract.SafetyLabels{
				RatingValues:   []string{"safe", "family"},
				FamilyFriendly: &friendly,
			},
			Images: []yagocrawlcontract.ImageMetadata{
				{URL: "https://example.org/image", AltText: "image"},
			},
			Metadata: map[string]string{"z": "last", "a": "first"},
		},
		Postings: []yagomodel.RWIPosting{
			{WordHash: "AAAAAAAAAAAA", Properties: map[string]string{"z": "last", "a": "first"}},
			{WordHash: "BBBBBBBBBBBB", Properties: map[string]string{"h": "CCCCCCCCCCCC"}},
		},
		Metadata: []yagomodel.URIMetadataRow{
			{Properties: map[string]string{"z": "last", "a": "first"}},
			{Properties: map[string]string{"url": "https://example.org/page"}},
		},
		ResponseValidators: &yagocrawlcontract.HTTPValidators{
			ETag:         `"entity"`,
			LastModified: "Tue, 01 Sep 2026 08:00:00 GMT",
		},
	}
}

func cloneEvidenceBatch(
	t *testing.T,
	batch yagocrawlcontract.IngestBatch,
) yagocrawlcontract.IngestBatch {
	t.Helper()
	raw, err := yagocrawlcontract.MarshalIngestBatch(batch)
	if err != nil {
		t.Fatal(err)
	}
	cloned, err := yagocrawlcontract.UnmarshalIngestBatch(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cloned
}

type observationContractShape struct {
	value any
	want  []string
}

func TestObservationEvidenceContractShape(t *testing.T) {
	tests := append(observationBatchShapes(), observationNestedShapes()...)
	for _, test := range tests {
		typeOf := reflect.TypeOf(test.value)
		t.Run(typeOf.String(), func(t *testing.T) {
			got := make([]string, 0, typeOf.NumField())
			for index := range typeOf.NumField() {
				field := typeOf.Field(index)
				got = append(
					got,
					fmt.Sprintf("%s:%s:%s", field.Name, field.Type, field.Tag.Get("json")),
				)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("contract shape = %q, want %q", got, test.want)
			}
		})
	}
}

func observationBatchShapes() []observationContractShape {
	return []observationContractShape{
		{
			yagocrawlcontract.IngestBatch{},
			[]string{
				"SourceURL:string:",
				"Provenance:[]uint8:",
				"ProfileHandle:string:",
				"ObservationID:string:",
				"ObservedAt:time.Time:",
				"SourceModifiedAt:time.Time:",
				"Removed:bool:",
				"Document:yagocrawlcontract.DocumentIngest:",
				"Postings:[]yagomodel.RWIPosting:",
				"Metadata:[]yagomodel.URIMetadataRow:",
				"ResponseValidators:*yagocrawlcontract.HTTPValidators:,omitempty",
				"NotModified:*yagocrawlcontract.NotModifiedObservation:,omitempty",
				"RedirectSourceURL:string:,omitempty",
			},
		},
		{
			yagocrawlcontract.DocumentIngest{},
			[]string{
				"ExtractionGeneration:uint64:,omitempty",
				"CanonicalURL:string:",
				"NormalizedURL:string:",
				"Title:string:",
				"Headings:[]string:",
				"ExtractedText:string:",
				"RawContentReference:string:",
				"Language:string:",
				"ContentType:string:",
				"FetchStatus:string:",
				"FetchedAt:time.Time:",
				"IndexedAt:time.Time:",
				"PublishedAt:time.Time:",
				"ModifiedAt:time.Time:",
				"FirstSeenAt:time.Time:",
				"ContentChangedAt:time.Time:",
				"DateConfidence:float64:",
				"DateSource:string:",
				"ContentHash:string:",
				"Outlinks:[]string:",
				"Inlinks:[]yagocrawlcontract.AnchorText:",
				"OutboundAnchors:[]yagocrawlcontract.OutboundAnchor:",
				"OutboundAnchorEvidenceKnown:bool:",
				"SafetyLabels:yagocrawlcontract.SafetyLabels:",
				"Images:[]yagocrawlcontract.ImageMetadata:",
				"Metadata:map[string]string:",
			},
		},
	}
}

func observationNestedShapes() []observationContractShape {
	return []observationContractShape{
		{
			yagocrawlcontract.AnchorText{},
			[]string{
				"URL:string:",
				"Text:string:",
				"NoFollow:bool:",
				"UserGenerated:bool:",
				"Sponsored:bool:",
			},
		},
		{
			yagocrawlcontract.OutboundAnchor{},
			[]string{
				"TargetURL:string:",
				"Text:string:",
				"NoFollow:bool:",
				"UserGenerated:bool:",
				"Sponsored:bool:",
			},
		},
		{
			yagocrawlcontract.SafetyLabels{},
			[]string{"RatingValues:[]string:", "FamilyFriendly:*bool:"},
		},
		{yagocrawlcontract.ImageMetadata{}, []string{"URL:string:", "AltText:string:"}},
		{
			yagomodel.RWIPosting{},
			[]string{"WordHash:yagomodel.Hash:", "Properties:map[string]string:"},
		},
		{yagomodel.URIMetadataRow{}, []string{"Properties:map[string]string:"}},
		{
			yagocrawlcontract.HTTPValidators{},
			[]string{"ETag:string:,omitempty", "LastModified:string:,omitempty"},
		},
		{
			yagocrawlcontract.NotModifiedObservation{},
			[]string{"Revision:yagocrawlcontract.DocumentRevision:"},
		},
		{
			yagocrawlcontract.DocumentRevision{},
			[]string{"ContentHash:string:", "ExtractionGeneration:uint64:", "FetchedAt:time.Time:"},
		},
	}
}

func storedEvidence(
	t *testing.T,
	engine *observationFaultEngine,
	batch yagocrawlcontract.IngestBatch,
) (int, string) {
	t.Helper()
	var record struct {
		FingerprintVersion int
		Fingerprint        string
	}
	raw := engine.buckets[urlObservationBucket][string(observationURLKey(batch.SourceURL))]
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record.FingerprintVersion, record.Fingerprint
}

func TestObservationIdentityFallbackAndTimeOrdering(t *testing.T) {
	batch := historyBatch("", time.Time{})
	batch.Document.FetchedAt = time.Date(2026, 9, 1, 8, 0, 0, 123, time.FixedZone("west", -3600))
	raw, err := yagocrawlcontract.MarshalIngestBatch(batch)
	if err != nil {
		t.Fatal(err)
	}
	identity := sha256.Sum256(raw)
	record, err := observationRecord(batch)
	if err != nil {
		t.Fatal(err)
	}
	if record.ObservationID != hex.EncodeToString(identity[:]) ||
		!record.ObservedAt.Equal(
			batch.Document.FetchedAt,
		) || record.ObservedAt.Location() != time.UTC {
		t.Fatalf("fallback record = %+v", record)
	}
	batch.ObservationID = "original-id"
	batch.ObservedAt = batch.Document.FetchedAt.Add(time.Second)
	record, err = observationRecord(batch)
	if err != nil || record.ObservationID != batch.ObservationID ||
		!record.ObservedAt.Equal(batch.ObservedAt) {
		t.Fatalf("explicit record = %+v, %v", record, err)
	}
	history, _ := openObservationFaultHistory(t)
	fallback := batch
	fallback.ObservationID = ""
	fallback.ObservedAt = time.Time{}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{fallback}); err != nil {
		t.Fatal(err)
	}
	dispositions, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{fallback, batch},
	)
	if err != nil || len(dispositions) != 2 || dispositions[0] != observationDuplicate ||
		dispositions[1] != observationApply {
		t.Fatalf("fallback and newer dispositions = %v, %v", dispositions, err)
	}
}

func TestObservationIdentityExplicitIDDoesNotRequirePayloadEncoding(t *testing.T) {
	batch := historyBatch("explicit", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	batch.Document.DateConfidence = math.NaN()
	record, err := observationRecord(batch)
	if err != nil || record.ObservationID != "explicit" ||
		!record.ObservedAt.Equal(batch.ObservedAt) {
		t.Fatalf("explicit identity = %+v, %v", record, err)
	}
	batch.ObservationID = ""
	if _, err := observationRecord(batch); err == nil {
		t.Fatal("unencodable fallback identity was accepted")
	}
}

func TestObservationEvidenceVectors(t *testing.T) {
	live := evidenceBatch()
	notModified := historyBatch("not-modified", live.ObservedAt)
	notModified.NotModified = &yagocrawlcontract.NotModifiedObservation{
		Revision: yagocrawlcontract.DocumentRevision{
			ContentHash:          "content",
			ExtractionGeneration: 2,
			FetchedAt:            live.ObservedAt,
		},
	}
	removed := historyBatch("removed", live.ObservedAt)
	removed.Removed = true
	tests := []struct {
		name  string
		batch yagocrawlcontract.IngestBatch
		want  string
	}{
		{"live", live, "4bc47d41f33d4434ebe1227f29bfcca3c4402613565624b26222547e638f58cc"},
		{
			"not modified",
			notModified,
			"a8d7531dbed0b4338737e033bb3a0e8f79103a6f92d070487b552f20a51c14ec",
		},
		{"removed", removed, "ecbd5d7dd79125e9d0f31f18954362746f334d8e740ad699ca570691e71d3f9a"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine := openObservationFaultHistory(t)
			if err := history.Complete(
				t.Context(),
				[]yagocrawlcontract.IngestBatch{test.batch},
			); err != nil {
				t.Fatal(err)
			}
			version, fingerprint := storedEvidence(t, engine, test.batch)
			if version != 1 || fingerprint != test.want {
				t.Fatalf(
					"fingerprint = version %d, %q, want version 1, %q",
					version,
					fingerprint,
					test.want,
				)
			}
		})
	}
}

func TestObservationEvidenceAcceptsEqualPayloadAndRejectsChanges(t *testing.T) {
	mutations := []struct {
		name string
		edit func(*yagocrawlcontract.IngestBatch)
	}{
		{"provenance", func(b *yagocrawlcontract.IngestBatch) { b.Provenance[0]++ }},
		{"profile", func(b *yagocrawlcontract.IngestBatch) { b.ProfileHandle += "-other" }},
		{
			"redirect source URL",
			func(b *yagocrawlcontract.IngestBatch) { b.RedirectSourceURL = "https://example.org/source" },
		},
		{
			"source time",
			func(b *yagocrawlcontract.IngestBatch) { b.SourceModifiedAt = b.SourceModifiedAt.Add(time.Nanosecond) },
		},
		{"removal", func(b *yagocrawlcontract.IngestBatch) { b.Removed = true }},
		{"title", func(b *yagocrawlcontract.IngestBatch) { b.Document.Title += " changed" }},
		{"document time", func(b *yagocrawlcontract.IngestBatch) {
			b.Document.FetchedAt = b.Document.FetchedAt.Add(time.Nanosecond)
		}},
		{
			"heading order",
			func(b *yagocrawlcontract.IngestBatch) { slices.Reverse(b.Document.Headings) },
		},
		{
			"outlink order",
			func(b *yagocrawlcontract.IngestBatch) { slices.Reverse(b.Document.Outlinks) },
		},
		{
			"inlink",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.Inlinks[0].Text += " changed" },
		},
		{
			"anchor",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.OutboundAnchors[0].NoFollow = false },
		},
		{
			"safety",
			func(b *yagocrawlcontract.IngestBatch) { *b.Document.SafetyLabels.FamilyFriendly = false },
		},
		{
			"image",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.Images[0].AltText += " changed" },
		},
		{
			"document map",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.Metadata["a"] = "changed" },
		},
		{"posting order", func(b *yagocrawlcontract.IngestBatch) { slices.Reverse(b.Postings) }},
		{
			"posting map",
			func(b *yagocrawlcontract.IngestBatch) { b.Postings[0].Properties["a"] = "changed" },
		},
		{"metadata order", func(b *yagocrawlcontract.IngestBatch) { slices.Reverse(b.Metadata) }},
		{
			"metadata map",
			func(b *yagocrawlcontract.IngestBatch) { b.Metadata[0].Properties["a"] = "changed" },
		},
		{
			"validators",
			func(b *yagocrawlcontract.IngestBatch) { b.ResponseValidators.ETag = `"other"` },
		},
		{
			"validator presence",
			func(b *yagocrawlcontract.IngestBatch) { b.ResponseValidators = nil },
		},
		{"list presence", func(b *yagocrawlcontract.IngestBatch) { b.Document.Images = nil }},
	}
	for _, test := range mutations {
		t.Run(test.name, func(t *testing.T) { testChangedObservation(t, test.edit) })
	}
}

func testChangedObservation(t *testing.T, edit func(*yagocrawlcontract.IngestBatch)) {
	t.Helper()
	history, _ := openObservationFaultHistory(t)
	original := evidenceBatch()
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{original}); err != nil {
		t.Fatal(err)
	}
	changed := cloneEvidenceBatch(t, original)
	edit(&changed)
	if _, err := history.Begin(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{changed},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Errorf("changed payload begin = %v", err)
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{changed},
	); !errors.Is(
		err,
		errObservationEvidenceConflict,
	) {
		t.Errorf("changed payload completion = %v", err)
	}
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{original})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("original duplicate = %v, %v", dispositions, err)
	}
}

func TestObservationEvidenceMapOrderAndPresence(t *testing.T) {
	history, _ := openObservationFaultHistory(t)
	original := evidenceBatch()
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{original}); err != nil {
		t.Fatal(err)
	}
	same := cloneEvidenceBatch(t, original)
	same.Document.Metadata = map[string]string{}
	same.Document.Metadata["a"] = "first"
	same.Document.Metadata["z"] = "last"
	same.Postings[0].Properties = map[string]string{}
	same.Postings[0].Properties["a"] = "first"
	same.Postings[0].Properties["z"] = "last"
	same.Metadata[0].Properties = map[string]string{}
	same.Metadata[0].Properties["a"] = "first"
	same.Metadata[0].Properties["z"] = "last"
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{same})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationDuplicate {
		t.Fatalf("reordered maps = %v, %v", dispositions, err)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{same}); err != nil {
		t.Fatal(err)
	}
	original.Document.Images = nil
	original.Document.Metadata = nil
	original.SourceURL = "https://example.org/empty"
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{original}); err != nil {
		t.Fatal(err)
	}
	present := cloneEvidenceBatch(t, original)
	present.Document.Images = []yagocrawlcontract.ImageMetadata{}
	if _, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{present}); err == nil {
		t.Error("nil and empty lists were treated as equal")
	}
	present = cloneEvidenceBatch(t, original)
	present.Document.Metadata = map[string]string{}
	if _, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{present}); err == nil {
		t.Error("nil and empty maps were treated as equal")
	}
}

func TestObservationEvidenceRejectsInvalidInputBeforeMutation(t *testing.T) {
	invalid := string([]byte{0xff})
	tests := []struct {
		name string
		edit func(*yagocrawlcontract.IngestBatch)
	}{
		{"source URL", func(b *yagocrawlcontract.IngestBatch) { b.SourceURL += invalid }},
		{
			"redirect source URL",
			func(b *yagocrawlcontract.IngestBatch) { b.RedirectSourceURL = invalid },
		},
		{"identity", func(b *yagocrawlcontract.IngestBatch) { b.ObservationID += invalid }},
		{"profile", func(b *yagocrawlcontract.IngestBatch) { b.ProfileHandle += invalid }},
		{"document", func(b *yagocrawlcontract.IngestBatch) { b.Document.Title += invalid }},
		{"heading", func(b *yagocrawlcontract.IngestBatch) { b.Document.Headings[0] += invalid }},
		{
			"anchor",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.OutboundAnchors[0].Text += invalid },
		},
		{
			"safety",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.SafetyLabels.RatingValues[0] += invalid },
		},
		{"image", func(b *yagocrawlcontract.IngestBatch) { b.Document.Images[0].URL += invalid }},
		{
			"document map key",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.Metadata[invalid] = "value" },
		},
		{
			"document map value",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.Metadata["a"] = invalid },
		},
		{
			"posting word",
			func(b *yagocrawlcontract.IngestBatch) { b.Postings[0].WordHash = yagomodel.Hash(invalid) },
		},
		{
			"posting key",
			func(b *yagocrawlcontract.IngestBatch) { b.Postings[0].Properties[invalid] = "value" },
		},
		{
			"posting value",
			func(b *yagocrawlcontract.IngestBatch) { b.Postings[0].Properties["a"] = invalid },
		},
		{
			"metadata key",
			func(b *yagocrawlcontract.IngestBatch) { b.Metadata[0].Properties[invalid] = "value" },
		},
		{
			"metadata value",
			func(b *yagocrawlcontract.IngestBatch) { b.Metadata[0].Properties["a"] = invalid },
		},
		{
			"validator",
			func(b *yagocrawlcontract.IngestBatch) { b.ResponseValidators.ETag += invalid },
		},
		{"not modified revision", func(b *yagocrawlcontract.IngestBatch) {
			b.NotModified = &yagocrawlcontract.NotModifiedObservation{
				Revision: yagocrawlcontract.DocumentRevision{ContentHash: invalid},
			}
		}},
		{
			"invalid number",
			func(b *yagocrawlcontract.IngestBatch) { b.Document.DateConfidence = math.NaN() },
		},
		{"invalid time", func(b *yagocrawlcontract.IngestBatch) {
			b.Document.IndexedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) { testInvalidObservation(t, test.edit) })
	}
}

func testInvalidObservation(t *testing.T, edit func(*yagocrawlcontract.IngestBatch)) {
	t.Helper()
	history, engine := openObservationFaultHistory(t)
	first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	first.SourceURL = "https://example.org/first"
	bad := evidenceBatch()
	edit(&bad)
	group := []yagocrawlcontract.IngestBatch{first, bad}
	if _, err := history.Begin(t.Context(), group); err == nil {
		t.Error("invalid payload was accepted by begin")
	}
	if err := history.Complete(t.Context(), group); err == nil {
		t.Error("invalid payload was accepted by completion")
	}
	if raw := engine.buckets[urlObservationBucket][string(observationURLKey(first.SourceURL))]; raw != nil {
		t.Errorf("valid predecessor was stored before invalid input was rejected: %s", raw)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{first}); err != nil {
		t.Fatalf("valid input was refused after validation failure: %v", err)
	}
}

func TestObservationEvidenceRejectsInvalidInlinkText(t *testing.T) {
	invalid := string([]byte{0xff})
	tests := []struct {
		name string
		edit func(*yagocrawlcontract.IngestBatch)
	}{
		{"URL", func(b *yagocrawlcontract.IngestBatch) { b.Document.Inlinks[0].URL += invalid }},
		{"text", func(b *yagocrawlcontract.IngestBatch) { b.Document.Inlinks[0].Text += invalid }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			history, engine := openCompletionHistory(t)
			first := historyBatch("first", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
			first.SourceURL = "https://example.org/first"
			valid := evidenceBatch()
			invalidBatch := cloneEvidenceBatch(t, valid)
			test.edit(&invalidBatch)
			batches := []yagocrawlcontract.IngestBatch{first, invalidBatch}
			if _, err := history.Begin(
				t.Context(),
				batches,
			); !errors.Is(
				err,
				errObservationInvalidUTF8,
			) {
				t.Fatalf("invalid inlink begin = %v", err)
			}
			if err := history.Complete(
				t.Context(),
				batches,
			); !errors.Is(
				err,
				errObservationInvalidUTF8,
			) {
				t.Fatalf("invalid inlink completion = %v", err)
			}
			if engine.puts != 0 || len(engine.buckets[urlObservationBucket]) != 0 {
				t.Fatalf("invalid inlink attempted %d writes", engine.puts)
			}
			batches[1] = valid
			if err := history.Complete(t.Context(), batches); err != nil {
				t.Fatalf("valid retry = %v", err)
			}
			dispositions, err := history.Begin(t.Context(), batches)
			if err != nil || len(dispositions) != 2 || dispositions[0] != observationDuplicate ||
				dispositions[1] != observationDuplicate {
				t.Fatalf("valid retry dispositions = %v, %v", dispositions, err)
			}
		})
	}
}

func TestObservationEvidenceLegacyAndUnsupportedRecords(t *testing.T) {
	base := historyBatch("legacy", time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC))
	tests := []struct {
		name string
		raw  string
		want error
	}{
		{
			"legacy",
			`{"ObservedAt":"2026-09-01T08:00:00Z","ObservationID":"legacy"}`,
			errObservationEvidenceLegacy,
		},
		{
			"unsupported",
			`{"ObservedAt":"2026-09-01T08:00:00Z","ObservationID":"legacy","FingerprintVersion":2,"Fingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`,
			errObservationEvidenceUnsupported,
		},
		{
			"malformed",
			`{"ObservedAt":"2026-09-01T08:00:00Z","ObservationID":"legacy","FingerprintVersion":1,"Fingerprint":"invalid"}`,
			errObservationEvidenceMalformed,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			testUnverifiableObservation(t, base, test.raw, test.want)
		})
	}
}

func testUnverifiableObservation(
	t *testing.T,
	base yagocrawlcontract.IngestBatch,
	raw string,
	want error,
) {
	t.Helper()
	history, engine := openObservationFaultHistory(t)
	key := string(observationURLKey(base.SourceURL))
	engine.buckets[urlObservationBucket][key] = []byte(raw)
	_, beginErr := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{base})
	if !errors.Is(beginErr, want) {
		t.Fatalf("unverifiable begin = %v, want %v", beginErr, want)
	}
	if err := history.Complete(
		t.Context(),
		[]yagocrawlcontract.IngestBatch{base},
	); !errors.Is(
		err,
		want,
	) {
		t.Errorf("unverifiable completion = %v, want %v", err, want)
	}
	if string(engine.buckets[urlObservationBucket][key]) != raw {
		t.Error("unverifiable record was changed")
	}
	newer := base
	newer.ObservationID = "newer"
	newer.ObservedAt = newer.ObservedAt.Add(time.Second)
	dispositions, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{newer})
	if err != nil || len(dispositions) != 1 || dispositions[0] != observationApply {
		t.Fatalf("newer observation = %v, %v", dispositions, err)
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{newer}); err != nil {
		t.Fatalf("newer observation was refused: %v", err)
	}
}

func TestObservationEvidenceNotModifiedRevisionChanges(t *testing.T) {
	history, _ := openObservationFaultHistory(t)
	batch := historyBatch("not-modified", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	batch.NotModified = &yagocrawlcontract.NotModifiedObservation{
		Revision: yagocrawlcontract.DocumentRevision{
			ContentHash:          "first",
			ExtractionGeneration: 1,
			FetchedAt:            batch.ObservedAt,
		},
	}
	if err := history.Complete(t.Context(), []yagocrawlcontract.IngestBatch{batch}); err != nil {
		t.Fatal(err)
	}
	changed := cloneEvidenceBatch(t, batch)
	changed.NotModified.Revision.ContentHash = "other"
	if _, err := history.Begin(t.Context(), []yagocrawlcontract.IngestBatch{changed}); err == nil {
		t.Fatal("changed not-modified revision was accepted")
	}
}
