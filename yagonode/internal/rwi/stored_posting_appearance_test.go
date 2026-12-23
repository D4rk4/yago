package rwi

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
)

const appearanceURLHash = "MNOPQRSTUVWX"

func appearanceProperties(overrides map[string]string) map[string]string {
	properties := map[string]string{
		yagomodel.ColURLHash:      appearanceURLHash,
		yagomodel.ColHitCount:     "3",
		yagomodel.ColTextPosition: "41",
	}
	for column, value := range overrides {
		properties[column] = value
	}

	return properties
}

func storedAppearanceRow(overrides map[string]string) []byte {
	return encodeStoredPosting(yagomodel.RWIPosting{Properties: appearanceProperties(overrides)})
}

func storedAppearanceRowWithout(column string) []byte {
	properties := appearanceProperties(nil)
	delete(properties, column)

	return encodeStoredPosting(yagomodel.RWIPosting{Properties: properties})
}

func requiredColumnsRow() *bytes.Buffer {
	data := storedPostingWithColumnMask(
		yagomodel.ColURLHash,
		yagomodel.ColHitCount,
		yagomodel.ColTextPosition,
	)
	data.WriteString(appearanceURLHash)

	return data
}

func rowWithExtra(key, value string) []byte {
	data := requiredColumnsRow()
	writeUvarint(data, 3)
	writeUvarint(data, 41)
	writeUvarint(data, 1)
	writeLengthPrefixed(data, []byte(key))
	writeLengthPrefixed(data, []byte(value))

	return data.Bytes()
}

func rowWithUnknownMaskBit() []byte {
	row := storedAppearanceRow(nil)
	row[4] |= 0x80

	return row
}

func rowWithPaddedNumbers() []byte {
	data := requiredColumnsRow()
	data.Write([]byte{0x83, 0x00, 0xa9, 0x00, 0x00})

	return data.Bytes()
}

func referenceAppearance(stored []byte) (BorrowedPostingAppearance, error) {
	entry, err := decodeStoredPosting("", stored)
	if err != nil {
		return BorrowedPostingAppearance{}, err
	}
	location, urlHashError := entry.URLHash()
	_, hitError := entry.Cardinal(yagomodel.ColHitCount)
	_, positionError := entry.Cardinal(yagomodel.ColTextPosition)
	flags, flagsError := entry.AppearanceFlags()
	if err := errors.Join(urlHashError, hitError, positionError, flagsError); err != nil {
		return BorrowedPostingAppearance{}, err
	}
	kind, known := entry.DocType()

	return BorrowedPostingAppearance{
		URLHash:          []byte(location),
		Language:         []byte(entry.Properties[yagomodel.ColLanguage]),
		ContentKind:      kind,
		ContentKindKnown: known,
		Flags:            flags,
	}, nil
}

func requireSameAppearance(t *testing.T, got, want BorrowedPostingAppearance) {
	t.Helper()
	if string(got.URLHash) != string(want.URLHash) ||
		string(got.Language) != string(want.Language) ||
		got.ContentKind != want.ContentKind ||
		got.ContentKindKnown != want.ContentKindKnown ||
		!bytes.Equal(got.Flags, want.Flags) ||
		(got.Flags == nil) != (want.Flags == nil) {
		t.Fatalf("typed = %+v, reference = %+v", got, want)
	}
}

func TestReadBorrowedAppearanceEqualsTheReferenceDecoder(t *testing.T) {
	everyColumn := make(map[string]string, len(storedPostingColumns))
	for position, column := range storedPostingColumns {
		everyColumn[column] = strconv.Itoa(1000 + position)
	}
	everyColumn[yagomodel.ColURLHash] = appearanceURLHash
	everyColumn[yagomodel.ColLanguage] = "en"
	everyColumn[yagomodel.ColFlags] = yagomodel.Encode([]byte{0, 0, 0x10, 0})
	everyColumn[yagomodel.ColDocType] = "116"
	largest := strconv.FormatUint(math.MaxUint64, 10)

	rows := map[string][]byte{
		"every column":        storedAppearanceRow(everyColumn),
		"required columns":    storedAppearanceRow(nil),
		"largest numbers":     storedAppearanceRow(map[string]string{"c": largest, "t": largest}),
		"zero numbers":        storedAppearanceRow(map[string]string{"c": "0", "t": "0", "d": "0"}),
		"largest doc type":    storedAppearanceRow(map[string]string{"d": "255"}),
		"non ascii language":  storedAppearanceRow(map[string]string{"l": "pł"}),
		"empty language":      storedAppearanceRow(map[string]string{"l": ""}),
		"empty flags":         storedAppearanceRow(map[string]string{"z": ""}),
		"high flag bytes":     storedAppearanceRow(map[string]string{"z": "________"}),
		"unnamed extras":      storedAppearanceRow(map[string]string{"extra": "é", "q": ""}),
		"unknown mask bit":    rowWithUnknownMaskBit(),
		"trailing bytes":      append(storedAppearanceRow(nil), 0xff, 0xff),
		"padded numbers":      rowWithPaddedNumbers(),
		"unnamed extra value": rowWithExtra("unnamed", "value"),
	}
	for name, stored := range rows {
		t.Run(name, func(t *testing.T) {
			want, err := referenceAppearance(stored)
			if err != nil {
				t.Fatalf("reference refused: %v", err)
			}
			got, ok := readBorrowedAppearance(stored)
			if !ok {
				t.Fatal("typed decoder refused a row the reference accepts")
			}
			requireSameAppearance(t, got, want)
		})
	}
}

func TestReadBorrowedAppearanceLeavesUnusualRowsToTheReferenceDecoder(t *testing.T) {
	rows := map[string][]byte{
		"property form":        []byte("ABCDEFGHIJKL{c=1,h=MNOPQRSTUVWX,t=2}"),
		"no url hash":          storedAppearanceRowWithout(yagomodel.ColURLHash),
		"no hit count":         storedAppearanceRowWithout(yagomodel.ColHitCount),
		"no text position":     storedAppearanceRowWithout(yagomodel.ColTextPosition),
		"url hash alphabet":    storedAppearanceRow(map[string]string{"h": "!!!!!!!!!!!!"}),
		"doc type over a byte": storedAppearanceRow(map[string]string{"d": "256"}),
		"extra names hits":     rowWithExtra(yagomodel.ColHitCount, "bad"),
		"extra names language": rowWithExtra(yagomodel.ColLanguage, "de"),
	}
	for name, stored := range rows {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeStoredPosting("", stored); err != nil {
				t.Fatalf("reference refused: %v", err)
			}
			if got, ok := readBorrowedAppearance(stored); ok {
				t.Fatalf("typed decoder accepted %+v", got)
			}
		})
	}
}

func malformedStoredPostings() map[string][]byte {
	rows := map[string][]byte{
		"empty value":           nil,
		"unknown version":       {0x02, 0x00, 0x00, 0x00, 0x00, 0x00},
		"truncated mask":        {storedPostingFormatV1, 0x00, 0x00, 0x00},
		"oversized language":    storedPostingWithOversizedColumn(),
		"oversized extra count": storedPostingWithOversizedExtrasCount(),
		"oversized extra value": storedPostingWithOversizedExtraValue(),
		"missing extra count":   storedPostingWithColumnMask().Bytes(),
	}
	overflowingNumber := requiredColumnsRow()
	overflowingNumber.Write(bytes.Repeat([]byte{0xff}, 11))
	rows["overflowing number"] = overflowingNumber.Bytes()

	oversizedFlags := storedPostingWithColumnMask(yagomodel.ColFlags)
	writeUvarint(oversizedFlags, declaredBytesBeyondRow)
	rows["oversized flags"] = oversizedFlags.Bytes()

	oversizedKey := storedPostingWithColumnMask()
	writeUvarint(oversizedKey, 1)
	writeUvarint(oversizedKey, declaredBytesBeyondRow)
	rows["oversized extra key"] = oversizedKey.Bytes()

	clean := rowWithExtra("unnamed", "value")
	for length := 1; length < len(clean); length++ {
		rows["truncated to "+strconv.Itoa(length)] = clean[:length]
	}

	return rows
}

func TestReadBorrowedAppearanceRefusesWhatTheReferenceDecoderRefuses(t *testing.T) {
	for name, stored := range malformedStoredPostings() {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeStoredPosting(
				"",
				stored,
			); !errors.Is(
				err,
				yagomodel.ErrBadRWIPosting,
			) {
				t.Fatalf("reference error = %v, want ErrBadRWIPosting", err)
			}
			if got, ok := readBorrowedAppearance(stored); ok {
				t.Fatalf("typed decoder accepted %+v", got)
			}
		})
	}
}

func FuzzReadBorrowedAppearance(f *testing.F) {
	_, everyColumn := everyColumnStoredPosting(f)
	f.Add(everyColumn)
	f.Add(storedAppearanceRow(map[string]string{"d": "116", "l": "en", "z": "AAAAAA"}))
	f.Add(rowWithExtra("unnamed", "value"))
	f.Add(rowWithExtra(yagomodel.ColHitCount, "9"))
	f.Add(rowWithPaddedNumbers())
	f.Add(rowWithUnknownMaskBit())
	f.Add([]byte(sampleRWILine))
	for _, stored := range malformedStoredPostings() {
		f.Add(stored)
	}
	f.Fuzz(func(t *testing.T, stored []byte) {
		got, ok := readBorrowedAppearance(stored)
		if !ok {
			return
		}
		want, err := referenceAppearance(stored)
		if err != nil {
			t.Fatalf("typed decoder accepted %x, reference refused: %v", stored, err)
		}
		requireSameAppearance(t, got, want)
	})
}

func TestReadBorrowedAppearanceAllocatesNothing(t *testing.T) {
	_, encoded := cleanStoredPosting(t)
	allocations := testing.AllocsPerRun(50, func() {
		if _, typed := readBorrowedAppearance(encoded); !typed {
			t.Fatal("typed decoder refused a clean row")
		}
	})
	if allocations != 0 {
		t.Fatalf("reading a stored posting allocated %.0f times, want none", allocations)
	}
}

func cleanStoredPosting(tb testing.TB) (yagomodel.RWIPosting, []byte) {
	tb.Helper()
	properties := make(map[string]string, len(storedPostingColumns))
	for position, column := range storedPostingColumns {
		if column == yagomodel.ColDocType {
			properties[column] = "1"

			continue
		}
		properties[column] = yagomodel.FormatRWICardinal(uint64(1000 + position))
	}
	properties[yagomodel.ColURLHash] = "MNOPQRSTUVWX"
	properties[yagomodel.ColLanguage] = "en"
	properties[yagomodel.ColFlags] = "AAAAAA"
	entry := yagomodel.RWIPosting{WordHash: "ABCDEFGHIJKL", Properties: properties}

	return entry, encodeStoredPosting(entry)
}

func BenchmarkReadBorrowedAppearance(b *testing.B) {
	entry, encoded := cleanStoredPosting(b)
	b.Run("reference", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := decodeStoredPosting(entry.WordHash, encoded); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("typed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, typed := readBorrowedAppearance(encoded); !typed {
				b.Fatal("typed decoder refused a clean row")
			}
		}
	})
}
