package searchindex

import (
	"fmt"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestBleveFilterUpgradeContinuesAfterCorruptStoredRecord(t *testing.T) {
	documents := filterBudgetDocuments()[:3]
	index := newFilterUpgradeFixture(t, documents)
	corrupt := documentID(documents[1])
	index.documents = filterUpgradeReadFailure{
		DocumentDirectory: index.documents,
		id:                corrupt,
		err:               fmt.Errorf("read document location: %w", documentstore.ErrCorruptRecord),
	}
	upgraded, err := index.upgradeBleveFilters(t.Context(), nil, time.Millisecond)
	if err != nil || upgraded != 2 {
		t.Fatalf("upgrade with a corrupt record = %d, %v", upgraded, err)
	}
	remaining, err := index.bleveFilterUpgradePage(t.Context(), nil)
	if err != nil || len(remaining) != 1 || remaining[0] != corrupt {
		t.Fatalf("unversioned entries = %v, %v", remaining, err)
	}
}
