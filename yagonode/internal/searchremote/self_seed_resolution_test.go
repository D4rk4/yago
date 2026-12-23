package searchremote

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagoproto"
)

type selfSeedSearch struct {
	peer         yagomodel.Seed
	asked        atomic.Int32
	reachability recordingPeerReachability
	config       Config
}

func newSelfSeedSearch(t *testing.T) *selfSeedSearch {
	t.Helper()
	search := &selfSeedSearch{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		search.asked.Add(1)
		message := yagoproto.SearchResponse{
			Count: 1, JoinCount: 1,
			Resources: []yagomodel.URIMetadataRow{
				metadataRow(t, hashFor("doc"), "https://example.org/doc.html", "Remote Result"),
			},
		}.Encode()
		writeFixtureResponse(t, w, message.Encode())
	}))
	t.Cleanup(server.Close)
	search.peer = serverSeed(t, server.URL)
	search.config = Config{
		Client:       server.Client(),
		Peers:        fakePeerSource{peers: []yagomodel.Seed{search.peer}},
		Reachability: &search.reachability,
	}

	return search
}

func (search *selfSeedSearch) run(ctx context.Context, t *testing.T) searchcore.Response {
	t.Helper()
	response, err := NewSearcher(search.config).Search(ctx, searchcore.Request{
		Terms: []string{"term"}, Source: searchcore.SourceGlobal, Limit: 10,
		ContentDomain: searchcore.ContentDomainText, Verify: searchcore.VerifyFalse,
	})
	if err != nil {
		t.Fatal(err)
	}

	return response
}

func TestSlowSelfSeedDoesNotConsumeThePeerTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reachability := &recordingPeerReachability{}
		peer := searchSeed(t, "peer")
		client := &http.Client{
			Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
				if err := request.Context().Err(); err != nil {
					return nil, fmt.Errorf("peer call: %w", err)
				}

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("count=0\n")),
				}, nil
			}),
		}

		response, err := NewSearcher(Config{
			Client:         client,
			Peers:          fakePeerSource{peers: []yagomodel.Seed{peer}},
			Reachability:   reachability,
			PerPeerTimeout: time.Second,
			OverallTimeout: time.Minute,
			SelfSeed: func(context.Context) yagomodel.Seed {
				time.Sleep(2 * time.Second)

				return searchSeed(t, "self")
			},
		}).Search(t.Context(), searchcore.Request{Terms: []string{"term"}, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}

		if len(response.PartialFailures) != 0 || len(reachability.unreachable) != 0 ||
			!slices.Equal(reachability.reachable, []yagomodel.Hash{peer.Hash}) {
			t.Fatalf("response = %#v, reachability = %#v", response, reachability)
		}
	})
}

func TestUnresolvedSelfSeedAsksNoPeer(t *testing.T) {
	for _, test := range []struct {
		name    string
		overall time.Duration
		source  func(context.Context, context.CancelFunc) yagomodel.Seed
		cause   searchcore.FailureCause
	}{
		{
			name: "source has no identity", overall: time.Minute,
			source: func(context.Context, context.CancelFunc) yagomodel.Seed {
				return yagomodel.Seed{}
			},
			cause: searchcore.FailureCauseUnavailable,
		},
		{
			name: "caller cancels first", overall: time.Minute,
			source: func(_ context.Context, cancel context.CancelFunc) yagomodel.Seed {
				cancel()

				return yagomodel.Seed{Hash: hashFor("self")}
			},
			cause: searchcore.FailureCauseCanceled,
		},
		{
			name: "search budget ends first", overall: time.Millisecond,
			source: func(ctx context.Context, _ context.CancelFunc) yagomodel.Seed {
				<-ctx.Done()

				return yagomodel.Seed{Hash: hashFor("self")}
			},
			cause: searchcore.FailureCauseDeadline,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			search := newSelfSeedSearch(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			search.config.OverallTimeout = test.overall
			search.config.SelfSeed = func(seedContext context.Context) yagomodel.Seed {
				return test.source(seedContext, cancel)
			}

			response := search.run(ctx, t)

			if search.asked.Load() != 0 || len(response.Results) != 0 {
				t.Fatalf("asked = %d, response = %#v", search.asked.Load(), response)
			}
			if len(search.reachability.unreachable) != 0 ||
				len(search.reachability.reachable) != 0 {
				t.Fatalf("reachability = %#v", search.reachability)
			}
			if len(response.PartialFailures) != 1 {
				t.Fatalf("failures = %#v", response.PartialFailures)
			}
			failure := response.PartialFailures[0]
			if failure.Source != searchcore.PartialFailureSourceRemoteStage ||
				failure.Diagnostic.Stage != searchcore.FailureStageRemoteStage ||
				failure.Diagnostic.Cause != test.cause {
				t.Fatalf("failure = %#v", failure)
			}
		})
	}
}
