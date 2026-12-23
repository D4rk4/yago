package searchremote

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

func TestPeerSearchRequestCarriesTheTimeWithTheMarginLeft(t *testing.T) {
	cases := map[string]struct {
		perPeerTimeout time.Duration
		wireTime       string
	}{
		"default timeout":      {DefaultPerPeerTimeout, "1000"},
		"custom timeout":       {3000 * time.Millisecond, "2800"},
		"timeout on margin":    {200 * time.Millisecond, "200"},
		"timeout below margin": {150 * time.Millisecond, "150"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			primary := remoteSearchRequest(
				searchcore.Request{Terms: []string{"term"}, Limit: 1},
				"",
				tc.perPeerTimeout,
			)
			abstract := abstractRemoteSearchRequest(
				searchcore.Request{Limit: 1},
				hashFor("term"),
				"",
				tc.perPeerTimeout,
			)
			secondary := secondaryRemoteSearchRequest(
				searchcore.Request{Limit: 1},
				[]yagomodel.Hash{},
				[]yagomodel.Hash{},
				"",
				tc.perPeerTimeout,
			)

			for _, request := range []yagoproto.SearchRequest{primary, abstract, secondary} {
				got := request.Form().Get(yagoproto.FieldTime)
				if got != tc.wireTime {
					t.Fatalf("%s = %q, want %q", yagoproto.FieldTime, got, tc.wireTime)
				}
			}
		})
	}
}
