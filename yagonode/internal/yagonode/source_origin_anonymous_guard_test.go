package yagonode

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestRemoteResultOriginRequiresSupplier(t *testing.T) {
	for _, tc := range []struct {
		name       string
		identities string
		want       string
	}{
		{"identified", `["hash:AAAAAAAAAAAA"]`, "peer"},
		{"anonymous", `[]`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var row searchcore.Result
			if err := json.Unmarshal(
				[]byte(`{"PeerIdentities":`+tc.identities+`}`),
				&row,
			); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(remoteResultDocument(row, time.Unix(1, 0)))
			if err != nil {
				t.Fatal(err)
			}
			var document struct{ Origin string }
			if err := json.Unmarshal(encoded, &document); err != nil {
				t.Fatal(err)
			}
			if document.Origin != tc.want {
				t.Fatalf("origin = %q, want %q", document.Origin, tc.want)
			}
		})
	}
}
