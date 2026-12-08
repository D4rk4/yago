package documentstore

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const inlinkSummaryTestURL = "https://target.example/summary"

var inlinkSummaryTestLocations = []struct {
	name     string
	location storedDocumentLocation
	bucket   vault.Name
}{
	{name: "legacy", location: storedDocumentLocation{}, bucket: bucketName},
	{
		name:     "ordered",
		location: storedDocumentLocation{admission: 1},
		bucket:   orderedDocumentBucketName,
	},
}

func inlinkSummaryTestDocument(inlinks []AnchorText) Document {
	return Document{
		NormalizedURL: inlinkSummaryTestURL,
		Title:         "Synthetic summary document",
		ExtractedText: strings.Repeat("sample text ", 50),
		Inlinks:       inlinks,
	}
}

func inlinkSummaryTestAnchors(text string) []AnchorText {
	return []AnchorText{{URL: "https://source.example/" + text, Text: text}}
}

func storeInlinkSummaryTestDocument(
	t *testing.T,
	documents documentVault,
	location storedDocumentLocation,
	inlinks []AnchorText,
) {
	t.Helper()
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		if location.admission > 0 {
			if err := documents.documentLocations.Put(
				tx,
				vault.Key(inlinkSummaryTestURL),
				location.admission,
			); err != nil {
				return fmt.Errorf("store summary test location: %w", err)
			}
		}

		return documents.putStoredDocument(tx, location, inlinkSummaryTestDocument(inlinks))
	}); err != nil {
		t.Fatal(err)
	}
}

func rewriteInlinkSummaryTestDocumentRaw(
	t *testing.T,
	engine *documentStorageFaultEngine,
	location storedDocumentLocation,
	bucket vault.Name,
	inlinks []AnchorText,
) {
	t.Helper()
	raw, err := (documentCodec{}).Encode(inlinkSummaryTestDocument(inlinks))
	if err != nil {
		t.Fatal(err)
	}
	key := vault.Key(inlinkSummaryTestURL)
	if location.admission > 0 {
		key, err = orderedDocumentKey(location.admission, inlinkSummaryTestURL)
		if err != nil {
			t.Fatal(err)
		}
	}
	engine.putRaw(bucket, key, raw)
}

func readInlinkSummaryTestInlinks(
	t *testing.T,
	documents documentVault,
) ([]AnchorText, *storedInlinkSummary) {
	t.Helper()
	var inlinks []AnchorText
	var repair *storedInlinkSummary
	if err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		document, summary, found, err := documents.readStoredDocumentInlinks(
			tx,
			inlinkSummaryTestURL,
		)
		if err != nil || !found {
			return errors.Join(err, errors.New("summary test document missing"))
		}
		inlinks, repair = document.Inlinks, summary

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return inlinks, repair
}

func readInlinkSummaryTestRow(
	t *testing.T,
	documents documentVault,
) (storedInlinkSummary, bool) {
	t.Helper()
	var summary storedInlinkSummary
	var found bool
	if err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		var err error
		summary, found, err = documents.inlinkSummaries.Get(tx, vault.Key(inlinkSummaryTestURL))
		if err != nil {
			return fmt.Errorf("read summary test row: %w", err)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return summary, found
}

func putInlinkSummaryTestRow(
	t *testing.T,
	documents documentVault,
	summary storedInlinkSummary,
) {
	t.Helper()
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.inlinkSummaries.Put(tx, vault.Key(inlinkSummaryTestURL), summary)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStoredInlinkSummaryFollowsDocumentWrites(t *testing.T) {
	for _, place := range inlinkSummaryTestLocations {
		t.Run(place.name, func(t *testing.T) {
			_, documents, _ := openDocumentStorageFaultVault(t)
			first := inlinkSummaryTestAnchors("first")
			storeInlinkSummaryTestDocument(t, documents, place.location, first)
			firstRow, found := readInlinkSummaryTestRow(t, documents)
			if !found || firstRow.Admission != place.location.admission ||
				!slices.Equal(firstRow.Inlinks, first) {
				t.Fatalf("summary after first write = %+v/%t", firstRow, found)
			}
			second := inlinkSummaryTestAnchors("second")
			storeInlinkSummaryTestDocument(t, documents, place.location, second)
			secondRow, _ := readInlinkSummaryTestRow(t, documents)
			if !slices.Equal(secondRow.Inlinks, second) ||
				secondRow.DocumentChecksum == firstRow.DocumentChecksum {
				t.Fatalf("summary after rewrite = %+v, first = %+v", secondRow, firstRow)
			}
			inlinks, repair := readInlinkSummaryTestInlinks(t, documents)
			if !slices.Equal(inlinks, second) || repair != nil {
				t.Fatalf("inlinks = %v, repair = %+v", inlinks, repair)
			}
		})
	}
}

func TestStoredInlinkSummaryIsReadOnlyForTheStoredRecord(t *testing.T) {
	substitute := inlinkSummaryTestAnchors("summary")
	stored := inlinkSummaryTestAnchors("stored")
	rewritten := inlinkSummaryTestAnchors("rewritten")
	for _, place := range inlinkSummaryTestLocations {
		cases := []struct {
			name    string
			prepare func(*testing.T, documentVault, *documentStorageFaultEngine, storedInlinkSummary)
			want    []AnchorText
		}{
			{
				name: "matching",
				prepare: func(t *testing.T, documents documentVault, _ *documentStorageFaultEngine, row storedInlinkSummary) {
					row.Inlinks = substitute
					putInlinkSummaryTestRow(t, documents, row)
				},
				want: substitute,
			},
			{
				name: "other_admission",
				prepare: func(t *testing.T, documents documentVault, _ *documentStorageFaultEngine, row storedInlinkSummary) {
					row.Admission++
					row.Inlinks = substitute
					putInlinkSummaryTestRow(t, documents, row)
				},
				want: stored,
			},
			{
				name: "other_checksum",
				prepare: func(t *testing.T, documents documentVault, _ *documentStorageFaultEngine, row storedInlinkSummary) {
					row.DocumentChecksum++
					row.Inlinks = substitute
					putInlinkSummaryTestRow(t, documents, row)
				},
				want: stored,
			},
			{
				name: "document_rewritten_without_summary",
				prepare: func(t *testing.T, documents documentVault, engine *documentStorageFaultEngine, row storedInlinkSummary) {
					row.Inlinks = substitute
					putInlinkSummaryTestRow(t, documents, row)
					rewriteInlinkSummaryTestDocumentRaw(
						t,
						engine,
						place.location,
						place.bucket,
						rewritten,
					)
				},
				want: rewritten,
			},
			{
				name: "corrupt",
				prepare: func(_ *testing.T, _ documentVault, engine *documentStorageFaultEngine, _ storedInlinkSummary) {
					engine.putRaw(
						storedInlinkSummaryBucket,
						vault.Key(inlinkSummaryTestURL),
						[]byte("{"),
					)
				},
				want: stored,
			},
		}
		for _, tc := range cases {
			t.Run(place.name+"/"+tc.name, func(t *testing.T) {
				_, documents, engine := openDocumentStorageFaultVault(t)
				storeInlinkSummaryTestDocument(t, documents, place.location, stored)
				row, _ := readInlinkSummaryTestRow(t, documents)
				tc.prepare(t, documents, engine, row)
				assertInlinkSummaryTestRead(t, documents, place.location, tc.want, substitute)
			})
		}
	}
}

func assertInlinkSummaryTestRead(
	t *testing.T,
	documents documentVault,
	location storedDocumentLocation,
	want []AnchorText,
	summarized []AnchorText,
) {
	t.Helper()
	inlinks, repair := readInlinkSummaryTestInlinks(t, documents)
	if !slices.Equal(inlinks, want) {
		t.Fatalf("inlinks = %v, want %v", inlinks, want)
	}
	if slices.Equal(want, summarized) != (repair == nil) {
		t.Fatalf("repair = %+v", repair)
	}
	if repair != nil && (repair.Admission != location.admission ||
		!slices.Equal(repair.Inlinks, want)) {
		t.Fatalf("repair = %+v", repair)
	}
}

func TestStoredInlinkSummaryRepairIsStoredByTargetMutation(t *testing.T) {
	_, documents, engine := openDocumentStorageFaultVault(t)
	stored := inlinkSummaryTestAnchors("stored")
	rewriteInlinkSummaryTestDocumentRaw(t, engine, storedDocumentLocation{}, bucketName, stored)
	replacement := outboundAnchorDocumentReplacement{
		sources: map[string]struct{}{"https://source.example/new": {}},
		contributions: map[string][]AnchorText{
			inlinkSummaryTestURL: {{URL: "https://source.example/new", Text: "new"}},
		},
	}
	prepare := func() outboundAnchorTargetMutation {
		var mutation outboundAnchorTargetMutation
		if err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
			var err error
			mutation, err = documents.prepareOutboundAnchorTargetMutation(
				tx,
				replacement,
				inlinkSummaryTestURL,
			)

			return err
		}); err != nil {
			t.Fatal(err)
		}

		return mutation
	}
	first := prepare()
	withoutSummary := first
	withoutSummary.inlinkSummary = nil
	if first.inlinkSummary == nil || first.storageRows() != withoutSummary.storageRows()+1 {
		t.Fatalf("first mutation summary = %+v", first.inlinkSummary)
	}
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.storeOutboundAnchorTargetMutation(tx, first)
	}); err != nil {
		t.Fatal(err)
	}
	if row, found := readInlinkSummaryTestRow(t, documents); !found ||
		!slices.Equal(row.Inlinks, stored) {
		t.Fatalf("stored summary = %+v/%t", row, found)
	}
	if second := prepare(); second.inlinkSummary != nil {
		t.Fatalf("second mutation summary = %+v", second.inlinkSummary)
	}
}

func TestStoredInlinkSummaryLeavesWithDeletedDocument(t *testing.T) {
	for _, place := range inlinkSummaryTestLocations {
		t.Run(place.name, func(t *testing.T) {
			_, documents, _ := openDocumentStorageFaultVault(t)
			storeInlinkSummaryTestDocument(
				t,
				documents,
				place.location,
				inlinkSummaryTestAnchors("a"),
			)
			if deleted, err := documents.deleteStoredDocument(
				t.Context(),
				inlinkSummaryTestURL,
			); err != nil ||
				!deleted {
				t.Fatalf("delete = %t/%v", deleted, err)
			}
			if _, found := readInlinkSummaryTestRow(t, documents); found {
				t.Fatal("deleted document kept its summary")
			}
		})
		t.Run(place.name+"/summary_delete_failure", func(t *testing.T) {
			_, documents, engine := openDocumentStorageFaultVault(t)
			storeInlinkSummaryTestDocument(
				t,
				documents,
				place.location,
				inlinkSummaryTestAnchors("a"),
			)
			failure := errors.New("summary delete failed")
			engine.deleteErrors[storedInlinkSummaryBucket] = failure
			if _, err := documents.deleteStoredDocument(
				t.Context(),
				inlinkSummaryTestURL,
			); !errors.Is(
				err,
				failure,
			) {
				t.Fatalf("delete with summary failure = %v", err)
			}
		})
	}
}

func TestPutStoredDocumentReportsInlinkSummaryFailures(t *testing.T) {
	for _, place := range inlinkSummaryTestLocations {
		for name, inject := range map[string]func(*documentStorageFaultEngine, error){
			"summary_put": func(engine *documentStorageFaultEngine, failure error) {
				engine.putErrors[storedInlinkSummaryBucket] = failure
			},
			"checksum_read": func(engine *documentStorageFaultEngine, failure error) {
				engine.readErrors[place.bucket] = failure
			},
		} {
			t.Run(place.name+"/"+name, func(t *testing.T) {
				_, documents, engine := openDocumentStorageFaultVault(t)
				failure := errors.New("summary write failed")
				inject(engine, failure)
				err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
					return documents.putStoredDocument(
						tx,
						place.location,
						inlinkSummaryTestDocument(nil),
					)
				})
				if !errors.Is(err, failure) {
					t.Fatalf("put error = %v", err)
				}
			})
		}
	}
}

func TestStoredInlinkSummaryReadRefusesInvalidOrderedIdentity(t *testing.T) {
	_, documents, _ := openDocumentStorageFaultVault(t)
	invalidURL := "https://target.example/" + strings.Repeat("a", yagomodel.MaximumURLIdentityBytes)
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.documentLocations.Put(tx, vault.Key(invalidURL), 1)
	}); err != nil {
		t.Fatal(err)
	}
	if err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		_, _, found, err := documents.readStoredDocumentInlinks(tx, invalidURL)
		if err == nil || found {
			t.Fatalf("invalid ordered identity = %t/%v", found, err)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenReportsInlinkSummaryRegistrationFailure(t *testing.T) {
	engine := newScriptedDocumentEngine()
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("provision failed")
	engine.provisionErrors[storedInlinkSummaryBucket] = failure
	if _, _, err := Open(storage); !errors.Is(err, failure) {
		t.Fatalf("open with summary provision failure = %v", err)
	}
}

func TestStoreOutboundAnchorTargetMutationReportsSummaryFailure(t *testing.T) {
	_, documents, engine := openDocumentStorageFaultVault(t)
	failure := errors.New("summary put failed")
	engine.putErrors[storedInlinkSummaryBucket] = failure
	err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.storeOutboundAnchorTargetMutation(tx, outboundAnchorTargetMutation{
			targetURL:     inlinkSummaryTestURL,
			inlinkSummary: &storedInlinkSummary{Inlinks: inlinkSummaryTestAnchors("a")},
		})
	})
	if !errors.Is(err, failure) {
		t.Fatalf("mutation with summary failure = %v", err)
	}
}

func TestStoredDocumentTargetMutationBudgetsWrittenSummary(t *testing.T) {
	_, documents, _ := openDocumentStorageFaultVault(t)
	document := inlinkSummaryTestDocument(inlinkSummaryTestAnchors("budget"))
	raw, err := (documentCodec{}).Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	mutation := outboundAnchorTargetMutation{
		targetURL:     inlinkSummaryTestURL,
		document:      document,
		storeDocument: true,
	}
	mutation.encodedBytes = outboundAnchorTargetMutationEncodedBytes(mutation)
	ceiling := writtenInlinkSummaryEncodedByteCeiling(document)
	if mutation.storageRows() != 2 ||
		mutation.encodedBytes != len(inlinkSummaryTestURL)+len(raw)+ceiling {
		t.Fatalf("rows = %d, bytes = %d", mutation.storageRows(), mutation.encodedBytes)
	}
	unchanged := outboundAnchorTargetMutation{targetURL: inlinkSummaryTestURL, document: document}
	if unchanged.storageRows() != 0 || outboundAnchorTargetMutationEncodedBytes(unchanged) != 0 {
		t.Fatalf("unchanged mutation rows = %d", unchanged.storageRows())
	}
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.storeOutboundAnchorTargetMutation(tx, mutation)
	}); err != nil {
		t.Fatal(err)
	}
	row, found := readInlinkSummaryTestRow(t, documents)
	if !found {
		t.Fatal("stored document has no summary")
	}
	if written := storedInlinkSummaryEncodedBytes(inlinkSummaryTestURL, &row); written > ceiling {
		t.Fatalf("written summary bytes = %d, ceiling = %d", written, ceiling)
	}
}
