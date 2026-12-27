package documentstore

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSupplierIdentityAdmissionSeparatesGuards(t *testing.T) {
	host := strings.Repeat(
		"a",
		63,
	) + "." + strings.Repeat(
		"b",
		63,
	) + "." + strings.Repeat(
		"c",
		63,
	) + "." + strings.Repeat(
		"d",
		51,
	)
	atLimit := "address:" + host + ":8090"
	aboveLimit := "address:" + host + "e:8090"
	if len(atLimit) != 256 || len(aboveLimit) != 257 {
		t.Fatalf("identity lengths = %d and %d", len(atLimit), len(aboveLimit))
	}
	for _, tc := range []struct {
		name, identity string
		want           bool
	}{
		{"valid hash", "hash:AAAAAAAAAAAA", true},
		{"valid address", "address:peer.example:8090", true},
		{"valid at limit", atLimit, true},
		{"valid above limit", aboveLimit, false},
		{"missing port", "address:missing-port", false},
		{"invalid host", "address:bad host:8090", false},
		{"invalid port", "address:peer.example:bad", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizedSupplierIdentities(t, tc.identity)
			if (len(got) == 1) != tc.want || tc.want && got[0] != tc.identity {
				t.Fatalf("identities = %q, want admission %t", got, tc.want)
			}
		})
	}
}

func normalizedSupplierIdentities(t *testing.T, identity string) []string {
	t.Helper()
	input, err := json.Marshal(struct {
		Origin         string
		PeerIdentities []string
	}{"peer", []string{identity}})
	if err != nil {
		t.Fatal(err)
	}
	var document Document
	if err := json.Unmarshal(input, &document); err != nil {
		t.Fatal(err)
	}
	output, err := json.Marshal(normalizedDocument(document))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct{ PeerIdentities []string }
	if err := json.Unmarshal(output, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded.PeerIdentities
}
