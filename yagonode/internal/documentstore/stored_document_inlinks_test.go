package documentstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestStoredDocumentInlinksReadParity(t *testing.T) {
	const targetURL = storedInlinksTestTargetURL
	cases := []struct {
		name      string
		identity  string
		field     string
		found     bool
		malformed bool
	}{
		{name: "valid", field: `,"ExtractedText":"body"`, found: true},
		{name: "corrupt_number", field: `,"ExtractedText":17`},
		{name: "null", field: `,"ExtractedText":null`, found: true},
		{name: "missing_text", found: true},
		{name: "empty", field: `,"ExtractedText":""`, found: true},
		{name: "escaped", field: `,"ExtractedText":"line\n\"quote\"\\path\u263a"`, found: true},
		{name: "wrong_nested_type", field: `,"ContentQuality":{"Score":"invalid"}`},
		{name: "malformed_text_then_valid", field: `,"ExtractedText":17,"ExtractedText":"body"`},
		{name: "wrong_text_then_valid", field: `,"ExtractedText":17,"Metadata":{"a":"ok"}`},
		{name: "wrong_text_then_wrong_nested", field: `,"ExtractedText":17,"Metadata":{"a":17}`},
		{name: "wrong_text_then_invalid_time", field: `,"ExtractedText":17,"FetchedAt":"invalid"`},
		{name: "invalid_json", malformed: true},
		{name: "wrong_identity", identity: "https://other.example/page"},
	}
	for _, location := range []struct {
		name    string
		ordered bool
	}{
		{name: "legacy"},
		{name: "ordered", ordered: true},
	} {
		for _, tc := range cases {
			t.Run(location.name+"/"+tc.name, func(t *testing.T) {
				_, documents, engine := openDocumentStorageFaultVault(t)
				raw := storedInlinksTestJSON(tc.identity, tc.field, tc.malformed)
				seedStoredInlinksRecord(t, documents, engine, storedInlinksTestRecord{
					targetURL: targetURL,
					ordered:   location.ordered,
					raw:       raw,
				})
				assertStoredInlinksReadParity(t, documents, targetURL, tc.found)
			})
		}
		t.Run(location.name+"/missing_record", func(t *testing.T) {
			_, documents, _ := openDocumentStorageFaultVault(t)
			if location.ordered {
				if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
					return documents.documentLocations.Put(tx, vault.Key(targetURL), 1)
				}); err != nil {
					t.Fatal(err)
				}
			}
			assertStoredInlinksReadParity(t, documents, targetURL, false)
		})
	}
}

func storedInlinksTestJSON(identity, field string, malformed bool) []byte {
	if identity == "" {
		identity = storedInlinksTestTargetURL
	}
	raw := []byte(fmt.Sprintf(
		`{"NormalizedURL":%q,"Inlinks":[{"URL":%q,"Text":"link"}]%s}`,
		identity, "https://source.example/page", field,
	))
	if malformed {
		return raw[:len(raw)-1]
	}
	return raw
}

const storedInlinksTestTargetURL = "https://target.example/page"

type storedInlinksTestRecord struct {
	targetURL string
	ordered   bool
	raw       []byte
}

func seedStoredInlinksRecord(
	t *testing.T,
	documents documentVault,
	engine *documentStorageFaultEngine,
	record storedInlinksTestRecord,
) {
	t.Helper()
	if !record.ordered {
		engine.putRaw(bucketName, vault.Key(record.targetURL), record.raw)
		return
	}
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.documentLocations.Put(tx, vault.Key(record.targetURL), 1)
	}); err != nil {
		t.Fatal(err)
	}
	key, err := orderedDocumentKey(1, record.targetURL)
	if err != nil {
		t.Fatal(err)
	}
	engine.putRaw(orderedDocumentBucketName, key, record.raw)
}

func assertStoredInlinksReadParity(
	t *testing.T,
	documents documentVault,
	targetURL string,
	wantFound bool,
) {
	t.Helper()
	err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		full, _, fullFound, fullErr := documents.readStoredDocument(tx, targetURL)
		projection, _, found, projectionErr := documents.readStoredDocumentInlinks(tx, targetURL)
		if fullFound != wantFound || found != fullFound ||
			(fullErr == nil) != (projectionErr == nil) {
			t.Fatalf(
				"full found=%t error=%v; projection found=%t error=%v",
				fullFound,
				fullErr,
				found,
				projectionErr,
			)
		}
		if !slices.Equal(projection.Inlinks, full.Inlinks) {
			t.Fatalf("full inlinks=%v; projection inlinks=%v", full.Inlinks, projection.Inlinks)
		}
		if found && (projection.NormalizedURL != targetURL || len(projection.Inlinks) != 1) {
			t.Fatalf(
				"projection identity=%q inlinks=%v",
				projection.NormalizedURL,
				projection.Inlinks,
			)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStoredDocumentInlinksReadErrors(t *testing.T) {
	const targetURL = "https://target.example/errors"
	for _, ordered := range []bool{false, true} {
		name := "legacy"
		bucket := bucketName
		if ordered {
			name = "ordered"
			bucket = orderedDocumentBucketName
		}
		t.Run(name, func(t *testing.T) {
			_, documents, engine := openDocumentStorageFaultVault(t)
			raw := []byte(fmt.Sprintf(`{"NormalizedURL":%q}`, targetURL))
			seedStoredInlinksRecord(t, documents, engine, storedInlinksTestRecord{
				targetURL: targetURL,
				ordered:   ordered,
				raw:       raw,
			})
			failure := errors.New("document read failed")
			engine.readErrors[bucket] = failure
			err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
				_, _, fullFound, fullErr := documents.readStoredDocument(tx, targetURL)
				_, _, found, projectionErr := documents.readStoredDocumentInlinks(tx, targetURL)
				if fullFound || found || !errors.Is(fullErr, failure) ||
					!errors.Is(projectionErr, failure) {
					t.Fatalf(
						"full=%t/%v projection=%t/%v",
						fullFound,
						fullErr,
						found,
						projectionErr,
					)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStoredDocumentInlinksTargetMutationPreservesRecord(t *testing.T) {
	for _, ordered := range []bool{false, true} {
		name := "legacy"
		if ordered {
			name = "ordered"
		}
		t.Run(name, func(t *testing.T) {
			oldMutation, oldBefore, oldAfter := targetMutationRecord(t, ordered, false)
			newMutation, newBefore, newAfter := targetMutationRecord(t, ordered, true)
			if !bytes.Equal(oldBefore, newBefore) || !bytes.Equal(oldAfter, newAfter) {
				t.Fatal("target records differ between read paths")
			}
			if !bytes.Equal(oldBefore, oldAfter) || !bytes.Equal(newBefore, newAfter) {
				t.Fatal("target mutation rewrote the stored document")
			}
			if !slices.Equal(oldMutation.anchors, newMutation.anchors) ||
				oldMutation.storeAnchors != newMutation.storeAnchors ||
				oldMutation.deleteAnchors != newMutation.deleteAnchors ||
				oldMutation.encodedBytes+storedInlinkSummaryEncodedBytes(
					newMutation.targetURL,
					newMutation.inlinkSummary,
				) != newMutation.encodedBytes ||
				newMutation.inlinkSummary == nil ||
				len(newMutation.inlinkSummary.Inlinks) != 2 ||
				oldMutation.refresh == nil || newMutation.refresh == nil ||
				!slices.Equal(
					oldMutation.refresh.ReplacedSources,
					newMutation.refresh.ReplacedSources,
				) {
				t.Fatalf("old mutation=%+v; new mutation=%+v", oldMutation, newMutation)
			}
		})
	}
}

func targetMutationRecord(
	t *testing.T,
	ordered bool,
	projected bool,
) (outboundAnchorTargetMutation, []byte, []byte) {
	t.Helper()
	_, documents, engine := openDocumentStorageFaultVault(t)
	targetURL := "https://target.example/article"
	sourceURL := "https://source.example/article"
	document := Document{
		NormalizedURL: targetURL,
		Title:         "Synthetic document",
		ExtractedText: strings.Repeat("sample text ", 200),
		Headings:      []string{"Heading"},
		Inlinks: []AnchorText{
			{URL: sourceURL, Text: "old"},
			{URL: "https://other.example/", Text: "retained"},
		},
		Metadata: map[string]string{"description": "sample"},
	}
	raw, err := (documentCodec{}).Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	seedStoredInlinksRecord(t, documents, engine, storedInlinksTestRecord{
		targetURL: targetURL,
		ordered:   ordered,
		raw:       raw,
	})
	replacement := outboundAnchorDocumentReplacement{
		sources:       map[string]struct{}{sourceURL: {}},
		contributions: map[string][]AnchorText{targetURL: {{URL: sourceURL, Text: "new"}}},
	}
	var mutation outboundAnchorTargetMutation
	err = documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		var readErr error
		if projected {
			mutation, readErr = documents.prepareOutboundAnchorTargetMutation(
				tx,
				replacement,
				targetURL,
			)
		} else {
			mutation, readErr = prepareFullDocumentTargetMutation(
				documents,
				tx,
				replacement,
				targetURL,
			)
		}
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := documents.vault.Update(t.Context(), func(tx *vault.Txn) error {
		return documents.storeOutboundAnchorTargetMutation(tx, mutation)
	}); err != nil {
		t.Fatal(err)
	}
	return mutation, raw, readTargetMutationRecord(t, documents, targetURL, ordered)
}

func readTargetMutationRecord(
	t *testing.T,
	documents documentVault,
	targetURL string,
	ordered bool,
) []byte {
	t.Helper()
	var after []byte
	if err := documents.vault.View(t.Context(), func(tx *vault.Txn) error {
		key := vault.Key(targetURL)
		bucket := bucketName
		if ordered {
			var keyErr error
			key, keyErr = orderedDocumentKey(1, targetURL)
			if keyErr != nil {
				return keyErr
			}
			bucket = orderedDocumentBucketName
		}
		var found bool
		after, found = tx.ReadBucketValue(bucket, key)
		if !found {
			return errors.New("stored target missing")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return after
}

func prepareFullDocumentTargetMutation(
	documents documentVault,
	tx *vault.Txn,
	replacement outboundAnchorDocumentReplacement,
	targetURL string,
) (outboundAnchorTargetMutation, error) {
	document, _, found, err := documents.readStoredDocument(tx, targetURL)
	if err != nil {
		return outboundAnchorTargetMutation{}, err
	}
	anchors, anchorsFound, err := documents.inboundAnchors.Get(tx, vault.Key(targetURL))
	if err != nil {
		return outboundAnchorTargetMutation{}, fmt.Errorf("read target anchors: %w", err)
	}
	current, pending, err := documents.inlinksAfterPendingRefresh(
		tx,
		targetURL,
		document.Inlinks,
		anchors,
	)
	if err != nil {
		return outboundAnchorTargetMutation{}, err
	}
	if !anchorsFound && found {
		anchors = current
	}
	mutation := replacedTargetAnchors(replacement, targetURL, anchors, anchorsFound)
	inlinks := inlinksAfterAnchorReplacement(
		current,
		anchors,
		replacement.sources,
		mutation.anchors,
	)
	if found && !slices.Equal(current, inlinks) {
		refresh := pending.merged(*inboundAnchorRefreshFor(replacement.sources))
		mutation.refresh = &refresh
	}
	mutation.encodedBytes = outboundAnchorTargetMutationEncodedBytes(mutation)
	return mutation, nil
}

func TestDiscardedDocumentTextMatchesStringDecode(t *testing.T) {
	for _, raw := range []string{`"body"`, `""`, `null`, `17`, `true`, `[]`, `{}`} {
		t.Run(raw, func(t *testing.T) {
			var full struct{ Text string }
			var projected struct{ Text discardedDocumentText }
			input := []byte(`{"Text":` + raw + `}`)
			fullErr := json.Unmarshal(input, &full)
			projectionErr := json.Unmarshal(input, &projected)
			if (fullErr == nil) != (projectionErr == nil) {
				t.Fatalf("full=%v projection=%v", fullErr, projectionErr)
			}
		})
	}
}
