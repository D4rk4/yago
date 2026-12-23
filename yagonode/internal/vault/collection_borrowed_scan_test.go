package vault

import (
	"errors"
	"slices"
	"testing"
)

func borrowedScanFixture(codec Codec[string]) (*Collection[string], *Txn, *scriptedBucket) {
	bucket := &scriptedBucket{values: map[string][]byte{
		"first":  []byte("one"),
		"second": []byte("two"),
	}}

	return &Collection[string]{name: "data", codec: codec},
		&Txn{etx: presenceTxn{bucket: bucket}},
		bucket
}

func TestScanBorrowedLendsTheStoredBytesAndDecodesThem(t *testing.T) {
	collection, tx, bucket := borrowedScanFixture(internalStringCodec{})
	var decoded []string
	err := collection.ScanBorrowed(tx, nil, func(value BorrowedValue[string]) (bool, error) {
		text, err := value.Decode()
		if err != nil {
			return false, err
		}
		if &value.Bytes()[0] != &bucket.values[keyWithValue(bucket, text)][0] {
			t.Fatalf("value %q was copied, want the stored bytes lent", text)
		}
		decoded = append(decoded, text)

		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(decoded, []string{"one", "two"}) {
		t.Fatalf("decoded = %v, want [one two]", decoded)
	}
}

func keyWithValue(bucket *scriptedBucket, text string) string {
	for key, value := range bucket.values {
		if string(value) == text {
			return key
		}
	}

	return ""
}

func TestScanBorrowedRefusesACorruptValueLikeScan(t *testing.T) {
	failure := errors.New("decode failed")
	collection, tx, _ := borrowedScanFixture(corruptValueCodec{failure: failure})
	scanned := collection.Scan(tx, nil, func(Key, string) (bool, error) {
		return true, nil
	})
	borrowed := collection.ScanBorrowed(tx, nil, func(value BorrowedValue[string]) (bool, error) {
		text, err := value.Decode()
		if text != "" {
			t.Fatalf("decoded = %q from a refused value", text)
		}

		return true, err
	})
	if !errors.Is(borrowed, ErrCorruptValue) || !errors.Is(borrowed, failure) {
		t.Fatalf("borrowed scan error = %v", borrowed)
	}
	if borrowed.Error() != scanned.Error() {
		t.Fatalf("borrowed scan error = %q, scan error = %q", borrowed, scanned)
	}
}

func TestScanBorrowedDecodesOnlyOnRequest(t *testing.T) {
	collection, tx, _ := borrowedScanFixture(corruptValueCodec{failure: errors.New("unused")})
	visited := 0
	err := collection.ScanBorrowed(tx, nil, func(BorrowedValue[string]) (bool, error) {
		visited++

		return false, nil
	})
	if err != nil || visited != 1 {
		t.Fatalf("visited = %d, error = %v, want one visit and no decode", visited, err)
	}
}

func TestScanBorrowedReportsAStorageFailure(t *testing.T) {
	failure := errors.New("scan failed")
	collection, tx, bucket := borrowedScanFixture(internalStringCodec{})
	bucket.scanErr = failure
	err := collection.ScanBorrowed(tx, nil, func(BorrowedValue[string]) (bool, error) {
		t.Fatal("visited a value of a failed scan")

		return false, nil
	})
	if !errors.Is(err, failure) || errors.Is(err, ErrCorruptValue) {
		t.Fatalf("borrowed scan error = %v", err)
	}
}
