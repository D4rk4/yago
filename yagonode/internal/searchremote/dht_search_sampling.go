package searchremote

import (
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
)

const dhtSearchCandidateWindow = 5

func orderDHTSearchTargets(
	peers []yagomodel.Seed,
	randomTargetIndex func(int) (int, error),
) error {
	if randomTargetIndex == nil {
		return nil
	}
	for unordered := len(peers); unordered > 1; unordered-- {
		index, err := randomTargetIndex(unordered)
		if err != nil {
			return fmt.Errorf("order dht search targets: %w", err)
		}
		if index < 0 || index >= unordered {
			return fmt.Errorf(
				"order dht search targets: index %d outside %d targets",
				index,
				unordered,
			)
		}
		peers[index], peers[unordered-1] = peers[unordered-1], peers[index]
	}

	return nil
}
