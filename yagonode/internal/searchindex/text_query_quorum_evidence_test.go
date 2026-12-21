package searchindex

import "testing"

func TestFindTextQueryEvidenceAdmitsLongQueryQuorum(t *testing.T) {
	terms := []string{"solar", "panel", "efficiency", "winter", "northern", "climate", "rooftop"}
	if _, found := FindTextQueryEvidence(
		t.Context(),
		"Rooftop solar panel guide",
		terms,
		"en",
	); !found {
		t.Fatal("three of seven content terms rejected")
	}
	if evidence, found := FindTextQueryEvidence(
		t.Context(),
		"Solar panel guide",
		terms,
		"en",
	); found {
		t.Fatalf("two of seven content terms admitted: %#v", evidence)
	}
}

func TestFindTextQueryEvidenceRequiresEveryIdentifierInQuorum(t *testing.T) {
	terms := []string{"x7q9", "driver", "update", "linux"}
	if evidence, found := FindTextQueryEvidence(
		t.Context(),
		"Linux driver update notes",
		terms,
		"en",
	); found {
		t.Fatalf("quorum without the identifier admitted: %#v", evidence)
	}
	if _, found := FindTextQueryEvidence(
		t.Context(),
		"X7Q9 Linux driver notes",
		terms,
		"en",
	); !found {
		t.Fatal("quorum with the identifier rejected")
	}
}

func TestFindTextQueryEvidenceQuorumKeepsTightestWitness(t *testing.T) {
	text := "solar news. Rooftop solar panel guide"
	evidence, found := FindTextQueryEvidence(
		t.Context(),
		text,
		[]string{"solar", "panel", "efficiency", "winter", "rooftop"},
		"en",
	)
	if !found || text[evidence.Start:evidence.End] != "Rooftop solar panel" {
		t.Fatalf("evidence = %#v, found = %v", evidence, found)
	}
}
