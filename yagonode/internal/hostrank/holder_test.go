package hostrank

import "testing"

func TestHolderServesEmptyTableBeforeFirstStore(t *testing.T) {
	holder := NewHolder()

	got := holder.Current()
	if got != nil || got.Len() != 0 {
		t.Fatalf("pre-store table = %v, want nil", got)
	}
	if got.Rank("anything") != 0 {
		t.Fatalf("pre-store rank = %v, want 0", got.Rank("anything"))
	}
}

func TestHolderStoreThenCurrentReturnsLatest(t *testing.T) {
	holder := NewHolder()

	first, err := NewAuthorityTable(
		[]AuthorityEntry{{Domain: "a", Evidence: AuthorityEvidence{Score: 0.5, Confidence: 0.4}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	holder.Store(first)
	if got := holder.Current().Rank("a"); got != 0.5 {
		t.Fatalf("stored rank = %v, want 0.5", got)
	}

	second, err := NewAuthorityTable(
		[]AuthorityEntry{{Domain: "b", Evidence: AuthorityEvidence{Score: 0.9, Confidence: 0.8}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	holder.Store(second)
	if got := holder.Current().Rank("a"); got != 0 {
		t.Fatalf("stale host still present after overwrite: %v", got)
	}
	if got := holder.Current().Rank("b"); got != 0.9 {
		t.Fatalf("overwritten rank = %v, want 0.9", got)
	}
}
