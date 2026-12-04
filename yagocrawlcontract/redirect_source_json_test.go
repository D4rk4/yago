package yagocrawlcontract

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRedirectSourceURLSurvivesIngestCodec(t *testing.T) {
	original := IngestBatch{SourceURL: "https://example.com/target"}
	data, err := json.Marshal(struct {
		IngestBatch
		RedirectSourceURL string `json:",omitempty"`
	}{IngestBatch: original, RedirectSourceURL: "https://example.com/source"})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := UnmarshalIngestBatch(data)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := MarshalIngestBatch(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded, data) {
		t.Fatalf("round-trip = %s, want %s", encoded, data)
	}
	var older legacyIngestBatch
	if err := json.Unmarshal(encoded, &older); err != nil || older.SourceURL != original.SourceURL {
		t.Fatalf("older node decoded %+v, error %v", older, err)
	}
}

func TestIngestBatchWithoutRedirectSourcePreservesEncoding(t *testing.T) {
	batch := IngestBatch{SourceURL: "https://example.com/target"}
	legacy, err := json.Marshal(legacyIngestBatch{SourceURL: batch.SourceURL})
	if err != nil {
		t.Fatal(err)
	}
	current, err := MarshalIngestBatch(batch)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, legacy) || bytes.Contains(current, []byte("RedirectSourceURL")) {
		t.Fatalf("encoding = %s, want %s without redirect source", current, legacy)
	}
}
