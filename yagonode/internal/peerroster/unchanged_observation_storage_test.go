package peerroster

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
)

type peerObservationCase struct {
	name     string
	observe  func(*testing.T, *roster, yagomodel.Seed)
	change   func(*testing.T, *roster, *yagomodel.Seed, *time.Time)
	wantName bool
}

func TestUnchangedPeerObservationsDoNotCommit(t *testing.T) {
	for _, testCase := range []peerObservationCase{
		{
			name: "potential",
			observe: func(_ *testing.T, r *roster, seed yagomodel.Seed) {
				r.ObservePotential(t.Context(), seed)
			},
			change: func(t *testing.T, _ *roster, seed *yagomodel.Seed, _ *time.Time) {
				*seed = internalSeed(t, "new-peer", "203.0.113.2")
			},
		},
		{
			name: "caller",
			observe: func(_ *testing.T, r *roster, seed yagomodel.Seed) {
				r.ObserveCaller(t.Context(), seed, yagomodel.PeerSenior)
			},
			change: func(_ *testing.T, _ *roster, seed *yagomodel.Seed, _ *time.Time) {
				seed.Name = yagomodel.Some("changed")
			},
			wantName: true,
		},
		{
			name: "answered responder",
			observe: func(t *testing.T, r *roster, seed yagomodel.Seed) {
				r.ObserveAnsweredResponder(t.Context(), seed, answeredOrigin(t, "http://203.0.113.1:8090"))
			},
			change: func(_ *testing.T, _ *roster, seed *yagomodel.Seed, _ *time.Time) {
				seed.Name = yagomodel.Some("changed")
			},
			wantName: true,
		},
		{
			name: "reachable",
			observe: func(t *testing.T, r *roster, seed yagomodel.Seed) {
				r.ConfirmReachable(t.Context(), seed.Hash)
			},
			change: func(_ *testing.T, _ *roster, _ *yagomodel.Seed, now *time.Time) {
				*now = now.Add(time.Second)
			},
		},
		{
			name: "discovery",
			observe: func(t *testing.T, r *roster, seed yagomodel.Seed) {
				r.Discover(t.Context(), seed)
			},
			change: func(_ *testing.T, _ *roster, seed *yagomodel.Seed, now *time.Time) {
				*now = now.Add(time.Second)
				seed.LastSeen = yagomodel.Some(yagomodel.NewSeedLastSeenUTC(*now))
				seed.Name = yagomodel.Some("changed")
			},
			wantName: true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			checkPeerObservationCommits(t, testCase)
		})
	}
}

func checkPeerObservationCommits(t *testing.T, testCase peerObservationCase) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "peerroster.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	opened, err := Open(
		t.Context(),
		storage,
		internalHashFor("local"),
		func() time.Time { return now },
		Capacity{Reservoir: 8, Active: 4},
	)
	if err != nil {
		t.Fatal(err)
	}
	r := opened.(*roster)
	seed := internalSeed(t, "peer", "203.0.113.1")
	if testCase.name == "reachable" {
		r.ObserveResponder(t.Context(), seed)
	}
	testCase.observe(t, r, seed)
	generation := rosterDatabaseGeneration(t, path)
	testCase.observe(t, r, seed)
	if got := rosterDatabaseGeneration(t, path); got != generation {
		t.Fatalf("unchanged observation generation = %d, want %d", got, generation)
	}
	testCase.change(t, r, &seed, &now)
	testCase.observe(t, r, seed)
	if got := rosterDatabaseGeneration(t, path); got != generation+1 {
		t.Fatalf("changed observation generation = %d, want %d", got, generation+1)
	}
	stored, found, err := r.PeerObservation(t.Context(), seed.Hash)
	if err != nil || !found {
		t.Fatalf("changed observation was not stored: %v", err)
	}
	if testCase.wantName {
		if name, _ := stored.Seed.Name.Get(); name != "changed" {
			t.Fatalf("stored name = %q", name)
		}
	}
	if testCase.name == "reachable" && !stored.LastSeen.Equal(now) {
		t.Fatalf("stored last seen = %v, want %v", stored.LastSeen, now)
	}
}

func rosterDatabaseGeneration(t *testing.T, path string) uint64 {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open roster generation: %v", err)
	}
	defer func() { _ = file.Close() }()
	first := make([]byte, 80)
	if _, err := io.ReadFull(file, first); err != nil {
		t.Fatalf("read first roster metadata: %v", err)
	}
	pageSize := binary.LittleEndian.Uint32(first[24:28])
	second := make([]byte, 80)
	if _, err := file.ReadAt(second, int64(pageSize)); err != nil {
		t.Fatalf("read second roster metadata: %v", err)
	}
	return max(binary.LittleEndian.Uint64(first[64:72]), binary.LittleEndian.Uint64(second[64:72]))
}
