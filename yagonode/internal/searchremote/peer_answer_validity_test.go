package searchremote

import (
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestPeerAnswerInvalidWithOffset(t *testing.T) {
	peer := searchSeed(t, "peer")
	row := metadataRow(t, hashFor("doc"), "https://example.org/doc.html", "Remote Result")
	resp := yagoproto.SearchResponse{
		Count:     2,
		Resources: []yagomodel.URIMetadataRow{row, row},
	}
	result := peerSearchResult{peer: peer, response: resp}

	req := searchcore.Request{Terms: []string{"term"}, Offset: 1, Limit: 1}
	invalid := peerAnswerInvalid(req, result, 1)

	if !invalid {
		t.Fatal("invalid = false, want true")
	}
}

func TestPeerAnswerInvalidWithOffsetValid(t *testing.T) {
	peer := searchSeed(t, "peer")
	row := metadataRow(t, hashFor("doc"), "https://example.org/doc.html", "Remote Result")
	resp := yagoproto.SearchResponse{
		Count:     2,
		Resources: []yagomodel.URIMetadataRow{row, row},
	}
	result := peerSearchResult{peer: peer, response: resp}

	req := searchcore.Request{Terms: []string{"term"}, Offset: 0, Limit: 1}
	invalid := peerAnswerInvalid(req, result, 1)

	if invalid {
		t.Fatal("invalid = true, want false")
	}
}
