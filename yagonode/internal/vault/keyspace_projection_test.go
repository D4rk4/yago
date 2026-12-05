package vault

import (
	"errors"
	"testing"
)

func TestProjectKeyspaceReadsSameValuesAndPreservesErrors(t *testing.T) {
	source := &Keyspace[string]{name: "documents", codec: JSONCodec[string]{}}
	projection := ProjectKeyspace(source, JSONCodec[struct{ Text string }]{})
	bucket := &scriptedBucket{values: map[string][]byte{
		"present": []byte(`{"Text":"value","Other":"ignored"}`),
		"corrupt": []byte(`{"Text":17}`),
	}}
	tx := &Txn{etx: presenceTxn{bucket: bucket}}
	value, found, err := projection.Get(tx, Key("present"))
	if err != nil || !found || value.Text != "value" {
		t.Fatalf("projected value=%+v found=%t error=%v", value, found, err)
	}
	if _, found, err := projection.Get(tx, Key("missing")); found || err != nil {
		t.Fatalf("missing value found=%t error=%v", found, err)
	}
	if _, found, err := projection.Get(
		tx,
		Key("corrupt"),
	); !found ||
		!errors.Is(err, ErrCorruptValue) {
		t.Fatalf("corrupt value found=%t error=%v", found, err)
	}
}
