package documentsearch

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	englishTextDocument   = "docAAAsiteAA"
	germanImageDocument   = "docBBBsiteBB"
	unpositionedDocument  = "docCCCsiteBB"
	uncountedDocument     = "docDDDsiteBB"
	oversizedKindDocument = "docEEEsiteAA"
	englishPlainDocument  = "docFFFsiteBB"
)

type decodingOnlyScan struct{ rwi.PostingIndex }

type storedBytes struct{}

func (storedBytes) Encode(value []byte) ([]byte, error) { return value, nil }

func (storedBytes) Decode(raw []byte) ([]byte, error) { return raw, nil }

func openScanIndex(t *testing.T, storage *vault.Vault) (rwi.PostingIndex, rwi.PostingReceiver) {
	t.Helper()
	directory, _, _, err := urlmeta.Open(storage)
	if err != nil {
		t.Fatalf("open url directory: %v", err)
	}
	index, receiver, _, err := rwi.Open(storage, directory, rwi.Config{BatchCap: 1000})
	if err != nil {
		t.Fatalf("open postings: %v", err)
	}

	return index, receiver
}

func storedScanIndex(t *testing.T, entries []yagomodel.RWIPosting) rwi.PostingIndex {
	t.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	index, receiver := openScanIndex(t, storage)
	if _, err := receiver.Receive(t.Context(), entries); err != nil {
		t.Fatalf("store postings: %v", err)
	}

	return index
}

func corruptScanIndex(t *testing.T, word yagomodel.Hash) rwi.PostingIndex {
	t.Helper()
	path := filepath.Join(t.TempDir(), "postings.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	rows, err := vault.Register(storage, rwi.PostingsBucket, storedBytes{})
	if err != nil {
		t.Fatalf("register rows: %v", err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		return rows.Put(tx, vault.Key(word.String()+englishTextDocument), []byte{1, 0xff})
	}); err != nil {
		t.Fatalf("store corrupt row: %v", err)
	}
	if err := storage.Close(); err != nil {
		t.Fatalf("close vault: %v", err)
	}
	reopened, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatalf("reopen vault: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("close reopened vault: %v", err)
		}
	})
	index, _ := openScanIndex(t, reopened)

	return index
}

func scanFixturePosting(
	word yagomodel.Hash,
	document string,
	properties map[string]string,
) yagomodel.RWIPosting {
	entry := yagomodel.RWIPosting{
		WordHash: word,
		Properties: map[string]string{
			yagomodel.ColURLHash:      document,
			yagomodel.ColHitCount:     "2",
			yagomodel.ColTextPosition: "7",
		},
	}
	for column, value := range properties {
		if value == "" {
			delete(entry.Properties, column)

			continue
		}
		entry.Properties[column] = value
	}

	return entry
}

func mixedScanFixture(word, excludedWord yagomodel.Hash) []yagomodel.RWIPosting {
	imageFlags := yagomodel.Encode([]byte{0, 0, 0x10, 0})

	return []yagomodel.RWIPosting{
		scanFixturePosting(word, englishTextDocument, map[string]string{
			yagomodel.ColLanguage: "en",
			yagomodel.ColDocType:  strconv.Itoa(yagomodel.DocTypeText),
			yagomodel.ColFlags:    imageFlags,
		}),
		scanFixturePosting(word, germanImageDocument, map[string]string{
			yagomodel.ColLanguage: "de",
			yagomodel.ColDocType:  strconv.Itoa(yagomodel.DocTypeImage),
		}),
		scanFixturePosting(word, unpositionedDocument, map[string]string{
			yagomodel.ColLanguage:     "en",
			yagomodel.ColTextPosition: "",
		}),
		scanFixturePosting(word, uncountedDocument, map[string]string{
			yagomodel.ColLanguage: "en",
			yagomodel.ColHitCount: "",
		}),
		scanFixturePosting(word, oversizedKindDocument, map[string]string{
			yagomodel.ColLanguage: "de",
			yagomodel.ColDocType:  "256",
			yagomodel.ColFlags:    imageFlags,
		}),
		scanFixturePosting(word, englishPlainDocument, map[string]string{
			yagomodel.ColLanguage:       "en",
			yagomodel.ColLocalLinkCount: "4",
		}),
		scanFixturePosting(excludedWord, englishPlainDocument, nil),
		scanFixturePosting(excludedWord, unpositionedDocument, map[string]string{
			yagomodel.ColTextPosition: "",
		}),
	}
}

func appearanceDocuments(appearances []termAppearance) []string {
	documents := make([]string, 0, len(appearances))
	for _, appearance := range appearances {
		documents = append(documents, appearance.documentIdentifier.String())
	}

	return documents
}

func TestScanTermReturnsTheSameRowsForEveryFilter(t *testing.T) {
	word, excludedWord := hashFor("w1"), hashFor("w2")
	index := storedScanIndex(t, mixedScanFixture(word, excludedWord))
	everyMatch := []string{
		englishTextDocument,
		germanImageDocument,
		oversizedKindDocument,
		englishPlainDocument,
	}
	cases := map[string]struct {
		criteria termAppearanceCriteria
		want     []string
	}{
		"no filter": {want: everyMatch},
		"language": {
			criteria: termAppearanceCriteria{language: "en"},
			want:     []string{englishTextDocument, englishPlainDocument},
		},
		"required document": {
			criteria: termAppearanceCriteria{
				requiredDocuments: documentSet([]yagomodel.Hash{germanImageDocument}),
			},
			want: []string{germanImageDocument},
		},
		"excluded document": {
			criteria: termAppearanceCriteria{
				excludedDocuments: documentSet([]yagomodel.Hash{germanImageDocument}),
			},
			want: []string{englishTextDocument, oversizedKindDocument, englishPlainDocument},
		},
		"site": {
			criteria: termAppearanceCriteria{siteHashes: []string{"siteAA"}},
			want:     []string{englishTextDocument, oversizedKindDocument},
		},
		"strict image": {
			criteria: termAppearanceCriteria{contentKind: imageContent, strictContentKind: true},
			want:     []string{germanImageDocument},
		},
		"image flag": {
			criteria: termAppearanceCriteria{contentKind: imageContent},
			want:     []string{englishTextDocument, oversizedKindDocument},
		},
		"required properties": {
			criteria: termAppearanceCriteria{
				requiredProperties: yagomodel.Bitfield{0, 0, 0x10, 0},
			},
			want: []string{englishTextDocument, oversizedKindDocument},
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			s := searcher{index: index}
			appearances, total, err := s.scanTerm(t.Context(), word, test.criteria, true)
			if err != nil {
				t.Fatal(err)
			}
			if got := appearanceDocuments(appearances); !slices.Equal(got, test.want) {
				t.Fatalf("documents = %v, want %v", got, test.want)
			}
			if total != len(test.want) {
				t.Fatalf("total = %d, want %d", total, len(test.want))
			}
			plain := searcher{index: decodingOnlyScan{index}}
			before, beforeTotal, err := plain.scanTerm(t.Context(), word, test.criteria, true)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(appearances, before) || total != beforeTotal {
				t.Fatalf("typed scan = %+v, decoded scan = %+v", appearances, before)
			}
		})
	}
}

func TestScanTermKeepsTheWholePostingOfARetainedRow(t *testing.T) {
	word := hashFor("w1")
	index := storedScanIndex(t, mixedScanFixture(word, hashFor("w2")))
	s := searcher{index: index, matchesPerTerm: 4}

	appearances, _, err := s.scanTerm(t.Context(), word, termAppearanceCriteria{}, true)
	if err != nil {
		t.Fatal(err)
	}
	last := appearances[len(appearances)-1]
	if last.posting.WordHash != word ||
		last.posting.Properties[yagomodel.ColLocalLinkCount] != "4" ||
		last.occurrences != 2 || last.textPosition != 7 || last.language != "en" {
		t.Fatalf("appearance = %+v", last)
	}
}

func TestScanTermCapsTheRowsAndCountsTheRest(t *testing.T) {
	word := hashFor("w1")
	s := searcher{
		index:          storedScanIndex(t, mixedScanFixture(word, hashFor("w2"))),
		matchesPerTerm: 1,
	}
	for exhaustive, wantTotal := range map[bool]int{true: 4, false: 2} {
		appearances, total, err := s.scanTerm(
			t.Context(), word, termAppearanceCriteria{}, exhaustive,
		)
		if err != nil {
			t.Fatal(err)
		}
		got := appearanceDocuments(appearances)
		if !slices.Equal(got, []string{englishTextDocument}) || total != wantTotal {
			t.Fatalf("exhaustive %t: documents = %v, total = %d", exhaustive, got, total)
		}
	}
}

func TestExcludedDocumentsReadsEveryRowOfAStoredWord(t *testing.T) {
	excludedWord := hashFor("w2")
	s := searcher{index: storedScanIndex(t, mixedScanFixture(hashFor("w1"), excludedWord))}

	want := documentSet([]yagomodel.Hash{unpositionedDocument, englishPlainDocument})
	for _, index := range []rwi.PostingIndex{s.index, decodingOnlyScan{s.index}} {
		excluded, err := searcher{index: index}.excludedDocuments(
			t.Context(), []yagomodel.Hash{excludedWord},
		)
		if err != nil || !reflect.DeepEqual(excluded, want) {
			t.Fatalf("excluded = %v, %v; want %v", excluded, err, want)
		}
	}
}

func TestScanTermRefusesACorruptStoredRow(t *testing.T) {
	word := hashFor("w1")
	index := corruptScanIndex(t, word)
	for name, lender := range map[string]rwi.PostingIndex{
		"typed scan":   index,
		"decoded scan": decodingOnlyScan{index},
	} {
		s := searcher{index: lender}
		_, _, scanned := s.scanTerm(t.Context(), word, termAppearanceCriteria{}, true)
		_, excluded := s.excludedDocuments(t.Context(), []yagomodel.Hash{word})
		for _, err := range []error{scanned, excluded} {
			if !errors.Is(err, vault.ErrCorruptValue) ||
				!errors.Is(err, yagomodel.ErrBadRWIPosting) {
				t.Fatalf("%s error = %v, want a corrupt posting", name, err)
			}
		}
	}
}

func TestScanTermDoesNotBuildAPostingForARejectedRow(t *testing.T) {
	const rows = 400
	word := hashFor("w1")
	entries := make([]yagomodel.RWIPosting, 0, rows)
	for row := range rows {
		entries = append(entries, scanFixturePosting(
			word,
			hashFor("u"+strconv.Itoa(row)).String(),
			map[string]string{yagomodel.ColLanguage: "de"},
		))
	}
	s := searcher{index: storedScanIndex(t, entries)}
	criteria := termAppearanceCriteria{language: "en"}

	allocations := testing.AllocsPerRun(10, func() {
		_, total, err := s.scanTerm(context.Background(), word, criteria, true)
		if err != nil || total != 0 {
			t.Fatalf("total = %d, error = %v", total, err)
		}
	})
	if allocations > rows*5/2 {
		t.Fatalf("rejecting %d rows allocated %.0f times", rows, allocations)
	}
}

func BenchmarkScanTerm(b *testing.B) {
	const rows = 1000
	word := hashFor("w1")
	entries := make([]yagomodel.RWIPosting, 0, rows)
	for row := range rows {
		entries = append(entries, scanFixturePosting(
			word,
			hashFor("u"+strconv.Itoa(row)).String(),
			map[string]string{
				yagomodel.ColLanguage:          "de",
				yagomodel.ColDocType:           strconv.Itoa(yagomodel.DocTypeText),
				yagomodel.ColFlags:             "AAAAAA",
				yagomodel.ColLocalLinkCount:    "4",
				yagomodel.ColExternalLinkCount: "5",
				yagomodel.ColURLLength:         "40",
				yagomodel.ColURLComponentCount: "3",
				yagomodel.ColTitleWordCount:    "6",
				yagomodel.ColTextWordCount:     "700",
				yagomodel.ColPhraseCount:       "80",
				yagomodel.ColPhrasePosition:    "9",
				yagomodel.ColPhraseRelativePos: "2",
				yagomodel.ColLastModified:      "20000",
				yagomodel.ColFreshUntil:        "20100",
				yagomodel.ColWordDistance:      "1",
				yagomodel.ColReserve:           "0",
			},
		))
	}
	storage, err := memvault.Open(0)
	if err != nil {
		b.Fatal(err)
	}
	directory, _, _, err := urlmeta.Open(storage)
	if err != nil {
		b.Fatal(err)
	}
	index, receiver, _, err := rwi.Open(storage, directory, rwi.Config{BatchCap: rows})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := receiver.Receive(b.Context(), entries); err != nil {
		b.Fatal(err)
	}
	for name, scan := range map[string]struct {
		criteria termAppearanceCriteria
		cap      int
		total    int
	}{
		"rejected":   {criteria: termAppearanceCriteria{language: "en"}},
		"kept":       {total: rows},
		"beyond_cap": {cap: 1, total: rows},
	} {
		b.Run(name, func(b *testing.B) {
			s := searcher{index: index, matchesPerTerm: scan.cap}
			b.ReportAllocs()
			for b.Loop() {
				_, total, err := s.scanTerm(b.Context(), word, scan.criteria, true)
				if err != nil || total != scan.total {
					b.Fatalf("total = %d, error = %v", total, err)
				}
			}
		})
	}
}
