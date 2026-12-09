package rwi

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPostingJournalCodecPreservesSignedTimestampBytes(t *testing.T) {
	const prefix = "01010100000000000000000000000000000000000000000000000000000000000000" +
		"414141414141414141414141"
	const suffix = "7b016101010000000000000000000000" +
		"0000000000000000000000000000000000000000000001424242424242424242424242" +
		"030565787472610576616c756501680c414141414141414141414141"
	for _, test := range []struct {
		name    string
		seconds int64
		encoded string
	}{
		{name: "negative", seconds: -1, encoded: "ffffffffffffffff"},
		{name: "zero", seconds: 0, encoded: "0000000000000000"},
		{name: "positive", seconds: 1, encoded: "0000000000000001"},
	} {
		t.Run(test.name, func(t *testing.T) {
			revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
			revision.Identity.ObservedAt = time.Unix(test.seconds, 123).UTC()
			record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
			codec := postingJournalCodec{limits: journalLimitsForTest()}
			raw, err := codec.Encode(record)
			if err != nil || hex.EncodeToString(raw) != prefix+test.encoded+suffix {
				t.Fatalf("encoded record = %x, %v", raw, err)
			}
			if charge, err := (&PostingJournal{limits: journalLimitsForTest()}).recordCharge(
				record,
			); err != nil ||
				charge != 4229 {
				t.Fatalf("charge = %d, %v; want 4229", charge, err)
			}
			decoded, err := codec.Decode(raw)
			if err != nil || !reflect.DeepEqual(decoded, record) {
				t.Fatalf("decoded record = %+v, %v", decoded, err)
			}
		})
	}
}

func TestPostingJournalCodecIdentityLengthBoundaries(t *testing.T) {
	for _, size := range []int{127, 128, 256} {
		revision := journalRevision(1, "AAAAAAAAAAAA", 1, strings.Repeat("a", size))
		record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
		codec := postingJournalCodec{limits: journalLimitsForTest()}
		raw, err := codec.Encode(record)
		if err != nil {
			t.Fatalf("encode identity length %d: %v", size, err)
		}
		decoded, err := codec.Decode(raw)
		if err != nil || !reflect.DeepEqual(decoded, record) {
			t.Fatalf("decode identity length %d: %+v, %v", size, decoded, err)
		}
		again, err := codec.Encode(decoded)
		if err != nil || !bytes.Equal(again, raw) {
			t.Fatalf("reencode identity length %d: %v", size, err)
		}
	}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, strings.Repeat("a", 257))
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	if _, err := codec.Encode(postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: revision}},
	}); !errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("oversized identity = %v", err)
	}
}

func TestPostingJournalDecodeCountBounds(t *testing.T) {
	for _, test := range []struct {
		name    string
		value   uint64
		maximum int
		valid   bool
	}{
		{name: "exact", value: 127, maximum: 127, valid: true},
		{name: "over budget", value: 128, maximum: 127},
		{name: "unrepresentable", value: ^uint64(0), maximum: 127},
	} {
		t.Run(test.name, func(t *testing.T) {
			var encoded [binary.MaxVarintLen64]byte
			count := binary.PutUvarint(encoded[:], test.value)
			got, err := readPostingJournalCount(bytes.NewReader(encoded[:count]), test.maximum)
			if test.valid {
				if err != nil || got != test.maximum {
					t.Fatalf("count = %d, %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrPostingJournalMalformed) {
				t.Fatalf("invalid count = %d, %v", got, err)
			}
		})
	}
}

func TestPostingJournalDecodeFieldLengthBounds(t *testing.T) {
	for _, test := range []struct {
		name    string
		raw     []byte
		maximum int
		want    string
		valid   bool
	}{
		{name: "empty", raw: []byte{0}, maximum: 0, valid: true},
		{name: "exact", raw: []byte{2, 'a', 'b'}, maximum: 2, want: "ab", valid: true},
		{name: "over budget", raw: []byte{2, 'a', 'b'}, maximum: 1},
		{name: "truncated", raw: []byte{2, 'a'}, maximum: 2},
		{name: "unrepresentable", raw: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}, maximum: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := readPostingJournalBytes(bytes.NewReader(test.raw), test.maximum)
			if test.valid {
				if err != nil || got != test.want {
					t.Fatalf("field = %q, %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrPostingJournalMalformed) {
				t.Fatalf("invalid field = %q, %v", got, err)
			}
		})
	}
}
