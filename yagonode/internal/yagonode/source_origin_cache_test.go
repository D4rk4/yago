package yagonode

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestRemoteCacheStoresPeerOriginAndSuppliers(t *testing.T) {
	cache, index, directory := newRoundTripCache(t)
	var row searchcore.Result
	if err := json.Unmarshal(
		[]byte(
			`{"URL":"https://example.test/a","Title":"Cached metadata","Snippet":"amber words","Source":"remote","PeerIdentities":["hash:AAAAAAAAAAAA","hash:BBBBBBBBBBBB"]}`,
		),
		&row,
	); err != nil {
		t.Fatal(err)
	}
	cache.store(t.Context(), []searchcore.Result{row})
	document, found, err := directory.Document(t.Context(), row.URL)
	if err != nil || !found {
		t.Fatalf("document found = %t, error = %v", found, err)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["Origin"] != "peer" {
		t.Errorf("origin = %v, want peer", fields["Origin"])
	}
	peers, ok := fields["PeerIdentities"].([]any)
	if !ok || len(peers) != 2 || peers[0] != "hash:AAAAAAAAAAAA" ||
		peers[1] != "hash:BBBBBBBBBBBB" {
		t.Errorf("peer identities = %v", fields["PeerIdentities"])
	}
	cache.store(t.Context(), []searchcore.Result{row})
	stats, err := index.Stats(t.Context())
	if err != nil || stats.Documents != 1 {
		t.Fatalf("index stats = %#v, error = %v", stats, err)
	}
}

func TestRemoteResultDocumentDetachesSupplierIdentities(t *testing.T) {
	var row searchcore.Result
	if err := json.Unmarshal([]byte(`{"PeerIdentities":["hash:AAAAAAAAAAAA"]}`), &row); err != nil {
		t.Fatal(err)
	}
	document := remoteResultDocument(row, time.Unix(1, 0))
	if err := json.Unmarshal([]byte(`{"PeerIdentities":["hash:BBBBBBBBBBBB"]}`), &row); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	var fields struct{ PeerIdentities []string }
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields.PeerIdentities) != 1 || fields.PeerIdentities[0] != "hash:AAAAAAAAAAAA" {
		t.Fatalf("supplier identities = %v", fields.PeerIdentities)
	}
}
