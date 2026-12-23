package searchremote

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
)

func TestDHTSearchAsksOnlyTheFiveNearestPeersInEveryOrder(t *testing.T) {
	peers := peersByRingDistance(t, "ABCDEFGH")
	orders := everyDHTSearchDraw(t, peers, dhtSearchPeerConfig{
		maxPeers:   DefaultMaxPeers,
		redundancy: 3,
	})

	asked := map[string]struct{}{}
	for order := range orders {
		for _, initial := range order {
			asked[string(initial)] = struct{}{}
		}
	}
	if got := sortedKeys(asked); got != "ABCDE" {
		t.Fatalf("asked peers = %q, want the five nearest ABCDE", got)
	}
	if len(orders) != 5*4*3 {
		t.Fatalf("distinct ordered picks = %d, want 60", len(orders))
	}
	for order, draws := range orders {
		if draws != orders["ABC"] {
			t.Fatalf("order %q has %d draws, ABC has %d", order, draws, orders["ABC"])
		}
	}
}

func TestDHTSearchWindowGrowsWithTheRedundancy(t *testing.T) {
	peers := peersByRingDistance(t, "ABCDEFGHI")
	selected, err := dhtSearchTargetsAtPosition(0, peers, dhtSearchPeerConfig{
		maxPeers:   DefaultMaxPeers,
		redundancy: 7,
		randomTargetIndex: func(upper int) (int, error) {
			return upper - 1, nil
		},
	})
	if err != nil {
		t.Fatalf("dhtSearchTargetsAtPosition: %v", err)
	}

	asked := []byte(peerInitials(selected))
	slices.Sort(asked)
	if string(asked) != "ABCDEFG" {
		t.Fatalf("asked peers = %q, want the seven nearest ABCDEFG", asked)
	}
}

func TestDHTSearchOrdersPicksWhenNoPeerIsLeftOut(t *testing.T) {
	peers := peersByRingDistance(t, "ABC")
	orders := everyDHTSearchDraw(t, peers, dhtSearchPeerConfig{redundancy: 3})

	want := []string{"ABC", "ACB", "BAC", "BCA", "CAB", "CBA"}
	if len(orders) != len(want) {
		t.Fatalf("orders = %v, want all six", orders)
	}
	for _, order := range want {
		if orders[order] != 1 {
			t.Fatalf("order %q has %d draws, want 1", order, orders[order])
		}
	}
}

func TestDHTSearchReportsRandomSourceFailureInPickAndOrder(t *testing.T) {
	failure := errors.New("entropy failed")
	cases := map[string]struct {
		initials  string
		successes int
		index     func(upper int) (int, error)
		want      string
	}{
		"pick failure": {
			initials: "ABCDEFGH",
			index:    func(int) (int, error) { return 0, failure },
			want:     "choose dht target: entropy failed",
		},
		"order failure after the pick": {
			initials:  "ABCDEFGH",
			successes: 3,
			index:     func(int) (int, error) { return 0, failure },
			want:      "order dht search targets: entropy failed",
		},
		"order failure without a pick": {
			initials: "ABC",
			index:    func(int) (int, error) { return 0, failure },
			want:     "order dht search targets: entropy failed",
		},
		"order index above the picks": {
			initials: "ABC",
			index:    func(upper int) (int, error) { return upper, nil },
			want:     "index 3 outside 3 targets",
		},
		"order index below zero": {
			initials: "ABC",
			index:    func(int) (int, error) { return -1, nil },
			want:     "index -1 outside 3 targets",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			draws := 0
			selected, err := dhtSearchTargetsAtPosition(
				0,
				peersByRingDistance(t, tc.initials),
				dhtSearchPeerConfig{
					redundancy: 3,
					randomTargetIndex: func(upper int) (int, error) {
						draws++
						if draws <= tc.successes {
							return 0, nil
						}

						return tc.index(upper)
					},
				},
			)
			if err == nil || selected != nil {
				t.Fatalf("selected %q, error %v, want only an error", peerInitials(selected), err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDHTSearchReturnsTheOnlyEligiblePeerWithoutADraw(t *testing.T) {
	selected, err := dhtSearchTargetsAtPosition(
		0,
		peersByRingDistance(t, "A"),
		dhtSearchPeerConfig{
			redundancy: 3,
			randomTargetIndex: func(int) (int, error) {
				return 0, errors.New("no draw is necessary")
			},
		},
	)
	if err != nil {
		t.Fatalf("dhtSearchTargetsAtPosition: %v", err)
	}
	if got := peerInitials(selected); got != "A" {
		t.Fatalf("selected = %q, want A", got)
	}
}

func TestDHTSearchKeepsNearestOrderWithoutARandomSource(t *testing.T) {
	selected, err := dhtSearchTargetsAtPosition(
		0,
		peersByRingDistance(t, "ABCDEFGH"),
		dhtSearchPeerConfig{redundancy: 3},
	)
	if err != nil {
		t.Fatalf("dhtSearchTargetsAtPosition: %v", err)
	}
	if got := peerInitials(selected); got != "ABC" {
		t.Fatalf("selected = %q, want ABC", got)
	}
}

func peersByRingDistance(t *testing.T, initials string) []yagomodel.Seed {
	t.Helper()
	peers := make([]yagomodel.Seed, 0, len(initials))
	for _, initial := range initials {
		peers = append(peers, searchSeed(t, string(initial)))
	}
	slices.Reverse(peers)

	return peers
}

func peerInitials(peers []yagomodel.Seed) string {
	var initials strings.Builder
	for _, peer := range peers {
		initials.WriteByte(peer.Hash.String()[0])
	}

	return initials.String()
}

func sortedKeys(set map[string]struct{}) string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	return strings.Join(keys, "")
}

func everyDHTSearchDraw(
	t *testing.T,
	peers []yagomodel.Seed,
	config dhtSearchPeerConfig,
) map[string]int {
	t.Helper()
	orders := map[string]int{}
	var script []int
	for {
		var bounds []int
		config.randomTargetIndex = func(upper int) (int, error) {
			if len(bounds) == len(script) {
				script = append(script, 0)
			}
			bounds = append(bounds, upper)

			return script[len(bounds)-1], nil
		}
		selected, err := dhtSearchTargetsAtPosition(0, peers, config)
		if err != nil {
			t.Fatalf("dhtSearchTargetsAtPosition: %v", err)
		}
		orders[peerInitials(selected)]++

		last := len(bounds) - 1
		for last >= 0 && script[last]+1 == bounds[last] {
			last--
		}
		if last < 0 {
			return orders
		}
		script = script[:last+1]
		script[last]++
	}
}
