package searchremote

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/tracectx"
	"github.com/D4rk4/yago/yagoproto"
)

type fanOutRecord map[string]any

func capturedFanOut(t *testing.T, config Config, ports []string) (string, []fanOutRecord) {
	t.Helper()
	var journal bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&journal, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	defer slog.SetDefault(previous)

	peers := make([]yagomodel.Seed, 0, len(ports))
	for _, port := range ports {
		peers = append(peers, serverSeedWithHash(t, "http://192.0.2.1:"+port, hashFor("peer"+port)))
	}
	config.Peers = fakePeerSource{peers: peers}
	config.MaxPeers = len(ports)
	config.Redundancy = len(ports)
	ctx, _ := tracectx.StartServerSpan(t.Context(), "")
	if _, err := NewSearcher(config).Search(ctx, searchcore.Request{
		Query: "zephyr", Terms: []string{"zephyr"}, Limit: 10,
	}); err != nil {
		t.Fatal(err)
	}

	text := journal.String()
	var records []fanOutRecord
	for line := range strings.Lines(text) {
		var record fanOutRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}

	return text, records
}

func assertFanOut(t *testing.T, records []fanOutRecord, level string, fields map[string]float64) {
	t.Helper()
	var found []fanOutRecord
	for _, record := range records {
		if record["msg"] == remoteFanOutMessage {
			found = append(found, record)
		}
	}
	if len(found) != 1 || found[0]["level"] != level || found[0]["serverSpanId"] == nil {
		t.Fatalf("fan-out records = %v", found)
	}
	for field, want := range fields {
		if found[0][field] != want {
			t.Errorf("%s = %v, want %v", field, found[0][field], want)
		}
	}
}

func peerOutcomes(records []fanOutRecord) map[any]any {
	outcomes := map[any]any{}
	for _, record := range records {
		if record["msg"] == remotePeerOutcomeMessage && record["level"] == "DEBUG" {
			outcomes[record["peerHash"]] = record["outcome"]
		}
	}

	return outcomes
}

func fanOutReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func rowsReply(t *testing.T) *http.Response {
	t.Helper()

	return fanOutReply(http.StatusOK, yagoproto.SearchResponse{
		Count: 1, JoinCount: 1,
		Resources: []yagomodel.URIMetadataRow{
			metadataRow(t, hashFor("doc"), "https://example.org/doc.html", "Remote Result"),
		},
	}.Encode().Encode())
}

func TestFanOutWithoutLossIsOneDebugLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exact := yagomodel.WordHash("zephyr").String()
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Port() == "8101" && r.URL.Query().Get(yagoproto.FieldQuery) == exact {
					time.Sleep(300 * time.Millisecond)

					return rowsReply(t), nil
				}

				return fanOutReply(http.StatusOK, "count=0\n"), nil
			}),
		}

		journal, records := capturedFanOut(t, Config{
			Client:     client,
			ExpandWord: func(word string) []string { return []string{word, word + "s"} },
		}, []string{"8101", "8102"})

		assertFanOut(t, records, "DEBUG", map[string]float64{
			"peersAsked": 2, "peersWithRows": 1, "peersEmpty": 1, "peersTimedOut": 0,
			"peersCut": 0, "peersFailed": 0,
			"slowestAnswerMilliseconds": 300, "elapsedMilliseconds": 300,
		})
		outcomes := peerOutcomes(records)
		if len(outcomes) != 2 || outcomes[hashFor("peer8101").String()] != "rows" ||
			outcomes[hashFor("peer8102").String()] != "empty" {
			t.Fatalf("peer outcomes = %v", outcomes)
		}
		if strings.Contains(journal, "zephyr") || strings.Contains(journal, "192.0.2.1") {
			t.Fatalf("journal holds query text or a peer address: %s", journal)
		}
	})
}

func TestFanOutWithLostPeersIsOneWarningLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					return fanOutReply(http.StatusInternalServerError, ""), nil
				}
				<-r.Context().Done()

				return nil, r.Context().Err()
			}),
		}

		_, records := capturedFanOut(t, Config{
			Client: client, Concurrency: 1,
			PerPeerTimeout: time.Second, OverallTimeout: 1500 * time.Millisecond,
		}, []string{"8101", "8102", "8103"})

		assertFanOut(t, records, "WARN", map[string]float64{
			"peersAsked": 3, "peersWithRows": 0, "peersEmpty": 0, "peersTimedOut": 1,
			"peersCut": 1, "peersFailed": 1,
			"slowestAnswerMilliseconds": 0, "elapsedMilliseconds": 1500,
		})
	})
}

func TestFanOutCountsAPeerWithOneLostCallAsLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		exact := yagomodel.WordHash("zephyr").String()
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get(yagoproto.FieldQuery) == exact {
					return fanOutReply(http.StatusInternalServerError, ""), nil
				}

				return rowsReply(t), nil
			}),
		}

		_, records := capturedFanOut(t, Config{
			Client:     client,
			ExpandWord: func(word string) []string { return []string{word, word + "s"} },
		}, []string{"8101"})

		assertFanOut(t, records, "WARN", map[string]float64{
			"peersAsked": 1, "peersWithRows": 0, "peersFailed": 1,
		})
	})
}

func TestFanOutThatAsksNoPeerIsOneDebugLine(t *testing.T) {
	_, records := capturedFanOut(t, Config{
		SelfSeed: func(context.Context) yagomodel.Seed { return yagomodel.Seed{} },
	}, []string{"8101"})

	assertFanOut(t, records, "DEBUG", map[string]float64{"peersAsked": 0})
	if len(records) != 1 {
		t.Fatalf("records = %v", records)
	}
}

func TestFanOutCountsUnreadableRowsAsAFailedPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return fanOutReply(http.StatusOK, yagoproto.SearchResponse{
					Count: 1, JoinCount: 1,
					Resources: []yagomodel.URIMetadataRow{metadataRow(
						t, hashFor("doc"), "https://example.org/doc.html",
						strings.Repeat("a", remoteMetadataTitleByteLimit+1),
					)},
				}.Encode().Encode()), nil
			}),
		}

		_, records := capturedFanOut(t, Config{Client: client}, []string{"8101"})

		assertFanOut(t, records, "WARN", map[string]float64{
			"peersAsked": 1, "peersWithRows": 0, "peersFailed": 1,
		})
	})
}

func TestFanOutWithOnlyTimedOutPeerIsWarn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()

				return nil, r.Context().Err()
			}),
		}

		_, records := capturedFanOut(t, Config{
			Client: client, Concurrency: 1,
			PerPeerTimeout: 500 * time.Millisecond, OverallTimeout: time.Second,
		}, []string{"8101"})

		assertFanOut(t, records, "WARN", map[string]float64{
			"peersAsked": 1, "peersWithRows": 0, "peersEmpty": 0, "peersTimedOut": 1,
			"peersCut": 0, "peersFailed": 0,
		})
	})
}

func TestFanOutCountsRowsDroppedByTheDecodedBudgetAsACut(t *testing.T) {
	peer := searchSeed(t, "peer")
	result := peerSearchResult{peer: peer, response: yagoproto.SearchResponse{
		Count: 1,
		Resources: []yagomodel.URIMetadataRow{
			metadataRow(t, hashFor("doc"), "https://example.org/doc.html", "Remote Result"),
		},
	}}
	remote := NewSearcher(Config{}).(searcher)
	remote.report = newFanOutReport()
	remote.report.observe(result)
	budget := newRemoteQueryBudget()
	budget.decodedBytesRemaining = 1

	remote.responseWithinBudget(
		t.Context(),
		searchcore.Request{Terms: []string{"term"}, Limit: 10},
		[]peerSearchResult{result},
		nil,
		budget,
	)

	if outcome := remote.report.peers[peer.Hash].outcome; outcome != peerCallCut {
		t.Fatalf("outcome = %s, want cut", peerCallOutcomeNames[outcome])
	}
}

func TestFanOutReportNamesACachedFirstRound(t *testing.T) {
	var journal bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&journal, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))
	defer slog.SetDefault(previous)
	swarm := cachingSearcher(t, &twoRoundPeer{t: t, rows: numberedHashes("row", 1)})
	for _, want := range []string{`"firstRoundCached":false`, `"firstRoundCached":true`} {
		journal.Reset()
		searchedURLs(t.Context(), t, swarm, twoWordRequest())
		if !strings.Contains(journal.String(), want) {
			t.Fatalf("journal = %s, want %s", journal.String(), want)
		}
	}
}
