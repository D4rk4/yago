package documentstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestUnchangedOldPageRetainsRecordAndProjectionOrigin(t *testing.T) {
	_, receiver, engine := openScriptedDocuments(t)
	first := unchangedRevisionDocument(unchangedRevisionFirstFetch)
	if _, err := receiver.Receive(t.Context(), []Document{first}); err != nil {
		t.Fatal(err)
	}
	key := scriptedOrderedDocumentKey(t, engine, unchangedRevisionURL)
	stored := bytes.Clone(engine.buckets[orderedDocumentBucketName][key])
	engine.putErrors[orderedDocumentBucketName] = errors.New("unchanged page rewritten")
	recrawl := unchangedRevisionDocument(unchangedRevisionSecondFetch)
	if err := json.Unmarshal([]byte(`{"Origin":"page"}`), &recrawl); err != nil {
		t.Fatal(err)
	}
	receipt, err := receiver.Receive(t.Context(), []Document{recrawl})
	if err != nil || len(receipt.CommittedDocuments) != 1 {
		t.Fatalf("unchanged recrawl = %#v, %v", receipt, err)
	}
	if !bytes.Equal(engine.buckets[orderedDocumentBucketName][key], stored) {
		t.Fatal("unchanged page record changed")
	}
	encoded, err := json.Marshal(receipt.CommittedDocuments[0])
	if err != nil {
		t.Fatal(err)
	}
	var committed map[string]any
	if err := json.Unmarshal(encoded, &committed); err != nil {
		t.Fatal(err)
	}
	if _, rewritten := committed["Origin"]; rewritten {
		t.Fatalf("unchanged page carried a new projected origin: %s", encoded)
	}
}
