package searchindex

import (
	"encoding/json"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestStoredCandidateKeepsExplicitPeerOriginWithContentType(t *testing.T) {
	var document documentstore.Document
	if err := json.Unmarshal(
		[]byte(
			`{"Origin":"peer","PeerIdentities":["hash:AAAAAAAAAAAA"],"ContentType":"text/html"}`,
		),
		&document,
	); err != nil {
		t.Fatal(err)
	}
	projection := newStoredCandidateProjection(document)
	encoded, err := json.Marshal(projection)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Origin string `json:"o"`
	}
	if err := json.Unmarshal(encoded, &stored); err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(projection.document("https://example.test/a"))
	if err != nil {
		t.Fatal(err)
	}
	var reconstructed struct{ Origin string }
	if err := json.Unmarshal(encoded, &reconstructed); err != nil {
		t.Fatal(err)
	}
	if stored.Origin != "peer" || reconstructed.Origin != "peer" {
		t.Fatalf("peer origin = %q, projected origin = %q", stored.Origin, reconstructed.Origin)
	}
}
