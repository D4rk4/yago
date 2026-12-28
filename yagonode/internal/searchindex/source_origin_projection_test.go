package searchindex

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2/search"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func projectedOrigin(t *testing.T, raw string) string {
	t.Helper()
	projection, err := decodeStoredCandidateProjection(&search.DocumentMatch{
		Fields: map[string]any{storedCandidateField: raw},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(projection.document("https://example.test/a"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	origin, _ := fields["Origin"].(string)
	return origin
}

func TestOldProjectionUsesContentTypeAsPageEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"downloaded page", `{"t":"Page","m":"text/html"}`, "page"},
		{"old peer copy", `{"t":"Copy"}`, ""},
		{"explicit peer copy", `{"o":"peer","pi":["hash:AAAAAAAAAAAA"],"m":"text/html"}`, "peer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := projectedOrigin(t, tc.raw); got != tc.want {
				t.Fatalf("origin = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProjectionOriginEqualsStoredDocumentOrigin(t *testing.T) {
	supplier := []string{"hash:AAAAAAAAAAAA"}
	for name, document := range map[string]documentstore.Document{
		"content type without a fetch time": {ContentType: "text/html"},
		"fetch time without a content type": {FetchedAt: time.Unix(1, 0)},
		"neither":                           {},
		"new delivery":                      {Origin: documentstore.ContentOriginPage},
		"peer copy":                         {Origin: documentstore.ContentOriginPeer, PeerIdentities: supplier},
	} {
		t.Run(name, func(t *testing.T) {
			want := documentstore.DocumentOrigin(document)
			if got := newStoredCandidateProjection(document).documentOrigin(); got != want {
				t.Fatalf("projected origin = %q, stored origin = %q", got, want)
			}
		})
	}
}

func TestIndexedProjectionChangesWhenOriginChanges(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://example.test/a",
		Title:         "Page",
		ExtractedText: "amber words",
	}
	first, err := bleveDocumentFromStore(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(
		[]byte(`{"Origin":"peer","PeerIdentities":["hash:AAAAAAAAAAAA"]}`),
		&document,
	); err != nil {
		t.Fatal(err)
	}
	second, err := bleveDocumentFromStore(document)
	if err != nil || first.Candidate == second.Candidate {
		t.Fatalf("origin change did not change candidate: %v", err)
	}
}
