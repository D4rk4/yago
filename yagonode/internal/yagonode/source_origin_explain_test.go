package yagonode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

type originExplainCase struct {
	name, origin          string
	localRank, remoteRank int
	independent, web      bool
}

func assertOriginExplainVotes(
	t *testing.T,
	explained searchExplainResponse,
	url string,
	tc originExplainCase,
) {
	t.Helper()
	var contributions map[string]searchExplainFusion
	for _, result := range explained.Results {
		if result.URL == url {
			contributions = make(map[string]searchExplainFusion)
			for _, vote := range result.Fusion {
				contributions[vote.Branch] = vote
			}
		}
	}
	if contributions == nil {
		t.Fatal("shared result missing from explanation")
	}
	wantLocal := searchcore.ReciprocalRankContribution(tc.localRank)
	wantRemote := searchcore.ReciprocalRankContribution(tc.remoteRank)
	if !tc.independent {
		if tc.localRank >= tc.remoteRank {
			wantLocal = 0
		} else {
			wantRemote = 0
		}
	}
	if contributions["local"].Rank != tc.localRank || contributions["peer"].Rank != tc.remoteRank ||
		contributions["local"].Contribution != wantLocal || contributions["peer"].Contribution != wantRemote {
		t.Fatalf(
			"contributions = %#v, want local %v and peer %v",
			contributions,
			wantLocal,
			wantRemote,
		)
	}
	if tc.web && contributions["web"].Contribution != searchcore.ReciprocalRankContribution(1) {
		t.Fatalf("web contribution = %#v", contributions)
	}
}

func TestSearchExplainReportsUsedFederationVotes(t *testing.T) {
	for _, tc := range []originExplainCase{
		{"peer stronger", "peer", 3, 1, false, false},
		{"local stronger", "peer", 1, 3, false, false},
		{"equal", "peer", 1, 1, false, false},
		{"unknown", "", 3, 1, false, false},
		{"page", "page", 3, 1, true, false},
		{"web added", "peer", 3, 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testOriginExplainVotes(t, tc)
		})
	}
}

func testOriginExplainVotes(t *testing.T, tc originExplainCase) {
	local := searchcore.Result{
		URL:    "https://example.test/shared",
		Source: searchcore.SourceLocal,
	}
	remote := searchcore.Result{URL: local.URL, Source: searchcore.SourceRemote}
	if err := json.Unmarshal(
		[]byte(
			fmt.Sprintf(`{"Origin":%q,"PeerIdentities":["hash:AAAAAAAAAAAA"]}`, tc.origin),
		),
		&local,
	); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(
		[]byte(`{"PeerIdentities":["hash:AAAAAAAAAAAA"]}`),
		&remote,
	); err != nil {
		t.Fatal(err)
	}
	localRows := make([]searchcore.Result, 0, tc.localRank)
	remoteRows := make([]searchcore.Result, 0, tc.remoteRank)
	for index := 1; index < tc.localRank; index++ {
		localRows = append(
			localRows,
			searchcore.Result{
				URL:    fmt.Sprintf("https://local.example/%d", index),
				Source: searchcore.SourceLocal,
			},
		)
	}
	for index := 1; index < tc.remoteRank; index++ {
		remoteRows = append(
			remoteRows,
			searchcore.Result{
				URL:    fmt.Sprintf("https://remote.example/%d", index),
				Source: searchcore.SourceRemote,
			},
		)
	}
	localRows, remoteRows = append(localRows, local), append(remoteRows, remote)
	federated := searchcore.NewFederatedSearcher(
		&globalSearchExplainScript{response: searchcore.Response{Results: localRows}},
		&globalSearchExplainScript{response: searchcore.Response{Results: remoteRows}},
	)
	response, err := federated.Search(
		t.Context(),
		searchcore.Request{Source: searchcore.SourceGlobal, Limit: 10},
	)
	if err != nil {
		t.Fatal(err)
	}
	if tc.web {
		response.Results = searchcore.FuseByReciprocalRank(
			response.Results,
			[]searchcore.Result{{URL: local.URL, Source: searchcore.SourceWeb}},
		)
	}
	recorder := postGlobalExplain(
		t,
		&globalSearchExplainScript{response: response},
		`{"query":"amber","scope":"global"}`,
	)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var explained searchExplainResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &explained); err != nil {
		t.Fatal(err)
	}
	assertOriginExplainVotes(t, explained, local.URL, tc)
}
