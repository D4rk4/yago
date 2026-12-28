package documentstore

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDocumentOriginDerivesLegacyPagesAndUnknownCopies(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  Document
		want string
	}{
		{"old page", Document{FetchedAt: time.Unix(1, 0)}, ContentOriginPage},
		{"old page without a fetch time", Document{ContentType: "text/html"}, ContentOriginPage},
		{"old copy", Document{}, ""},
		{"peer without suppliers", Document{Origin: ContentOriginPeer}, ""},
		{"peer with supplier", Document{Origin: ContentOriginPeer, PeerIdentities: []string{"hash:AAAAAAAAAAAA"}}, ContentOriginPeer},
		{"explicit page", Document{Origin: ContentOriginPage}, ContentOriginPage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DocumentOrigin(tc.doc); got != tc.want {
				t.Fatalf("origin = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStoredSupplierIdentitiesAreStableBoundedAndDetached(t *testing.T) {
	identities := []string{
		"hash:AAAAAAAAAAAA", "hash:AAAAAAAAAAAA", "hash:bad",
		"address:peer.example:8090", "address:missing-port", "address:bad host:8090",
		"address:peer.example:bad", "seed:anonymous", strings.Repeat("a", 257),
	}
	for index := 0; index < 70; index++ {
		identities = append(identities, fmt.Sprintf("address:peer-%03d.example:8090", index))
	}
	document := normalizedDocument(Document{Origin: ContentOriginPeer, PeerIdentities: identities})
	if len(document.PeerIdentities) != 64 || document.PeerIdentities[0] != "hash:AAAAAAAAAAAA" ||
		document.PeerIdentities[1] != "address:peer.example:8090" {
		t.Fatalf("bounded identities = %v", document.PeerIdentities)
	}
	identities[0] = "hash:BBBBBBBBBBBB"
	if document.PeerIdentities[0] != "hash:AAAAAAAAAAAA" {
		t.Fatal("stored identities share the input slice")
	}
	valid := []string{"hash:AAAAAAAAAAAA", "address:peer.example:8090"}
	if got := boundedPeerIdentities(valid); !reflect.DeepEqual(got, valid) {
		t.Fatalf("valid identities changed: %v", got)
	}
	unknown := normalizedDocument(
		Document{Origin: ContentOriginPeer, PeerIdentities: []string{"seed:anonymous"}},
	)
	if unknown.Origin != "" || len(unknown.PeerIdentities) != 0 {
		t.Fatalf("anonymous origin = %#v", unknown)
	}
}
