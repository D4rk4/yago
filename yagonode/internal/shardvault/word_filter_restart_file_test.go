package shardvault

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"testing"

	"github.com/FastFilter/xorfilter"
	"github.com/cespare/xxhash/v2"
)

type countedWordFilterReader struct {
	reader *bytes.Reader
	read   int
	calls  int
}

func (reader *countedWordFilterReader) Read(data []byte) (int, error) {
	n, err := reader.reader.Read(data)
	reader.read += n
	reader.calls++
	if err != nil {
		return n, fmt.Errorf("read counted word filter: %w", err)
	}
	return n, nil
}

func TestWordFilterHeaderRejectsBeforeBodyRead(t *testing.T) {
	identity := wordFilterIdentity{
		bucket: 11, width: 8, device: 12, inode: 13, transaction: 14,
		modified: 15, generation: [16]byte{16, 17}, hasGeneration: true,
	}
	static, err := xorfilter.NewBinaryFuse[uint8]([]uint64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	valid := encodeWordFilterFile(identity, &wordFilter{static: static})
	tests := []struct {
		name   string
		offset int
	}{
		{"magic", 0},
		{"version", 8},
		{"bucket", 12},
		{"width", 20},
		{"device", 28},
		{"inode", 36},
		{"transaction", 44},
		{"mtime", 52},
		{"generation", 60},
		{"geometry", 84},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := append([]byte(nil), valid...)
			data[test.offset] ^= 0x80
			assertWordFilterHeaderRejected(t, data, int64(len(data)), identity)
		})
	}
	withoutGeneration := identity
	withoutGeneration.hasGeneration = false
	assertWordFilterHeaderRejected(t, valid, int64(len(valid)), withoutGeneration)
	for _, size := range []int64{int64(len(valid) - 1), int64(len(valid) + 1), 1 << 30} {
		assertWordFilterHeaderRejected(t, valid, size, identity)
	}
	oversizedSide := append([]byte(nil), valid...)
	sideKeys := len(static.Fingerprints)/8 + 1
	binary.LittleEndian.PutUint64(oversizedSide[108:116], uint64(sideKeys))
	assertWordFilterHeaderRejected(t, oversizedSide, int64(len(valid)+sideKeys*8), identity)
	reader := &countedWordFilterReader{reader: bytes.NewReader(valid)}
	filter, err := decodeWordFilterFile(reader, int64(len(valid)), identity)
	if err != nil || reader.read != len(valid) || !filter.mayContain(1) {
		t.Fatalf("valid file = %v, read %d, error %v", filter, reader.read, err)
	}
}

func assertWordFilterHeaderRejected(
	t *testing.T,
	data []byte,
	size int64,
	identity wordFilterIdentity,
) {
	t.Helper()
	reader := &countedWordFilterReader{reader: bytes.NewReader(data)}
	if filter, err := decodeWordFilterFile(reader, size, identity); err == nil || filter != nil {
		t.Fatalf("invalid header accepted: %v, %v", filter, err)
	}
	if reader.read != wordFilterFileHeaderSize {
		t.Fatalf("read %d bytes before rejecting header", reader.read)
	}
}

func TestWordFilterFileKeepsOnlyUncoveredSideTerms(t *testing.T) {
	static, err := xorfilter.NewBinaryFuse[uint8]([]uint64{1, 2, 3, 4, 5, 6, 7, 8})
	if err != nil {
		t.Fatal(err)
	}
	uncovered := uint64(100)
	for static.Contains(uncovered) {
		uncovered++
	}
	identity := wordFilterIdentity{
		bucket: 11, width: 8, device: 12, inode: 13, transaction: 14,
		modified: 15, generation: [16]byte{16, 17}, hasGeneration: true,
	}
	file := encodeWordFilterFile(identity, &wordFilter{
		static: static,
		side:   map[uint64]struct{}{1: {}, uncovered: {}},
	})
	restored, err := decodeWordFilterFile(bytes.NewReader(file), int64(len(file)), identity)
	if err != nil {
		t.Fatalf("decode filter: %v", err)
	}
	if _, present := restored.side[1]; present {
		t.Fatal("covered term was retained in the side set")
	}
	if _, present := restored.side[uncovered]; !present || len(restored.side) != 1 {
		t.Fatalf("uncovered term not retained: %v", restored.side)
	}
	if !restored.mayContain(1) || !restored.mayContain(uncovered) {
		t.Fatal("decoded filter missed an admitted term")
	}
}

func TestWordFilterFileRejectsInvalidLengthsAndSegments(t *testing.T) {
	static, err := xorfilter.NewBinaryFuse[uint8]([]uint64{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	identity := wordFilterIdentity{hasGeneration: true}
	valid := encodeWordFilterFile(identity, &wordFilter{static: static})
	tests := []struct {
		name   string
		change func([]byte) []byte
	}{
		{name: "length", change: func(data []byte) []byte { return append(data, 0) }},
		{
			name:   "fingerprint count",
			change: func(data []byte) []byte { binary.LittleEndian.PutUint64(data[100:108], ^uint64(0)); return data },
		},
		{
			name:   "segment length",
			change: func(data []byte) []byte { binary.LittleEndian.PutUint32(data[84:88], 0); return data },
		},
		{
			name:   "segment mask",
			change: func(data []byte) []byte { binary.LittleEndian.PutUint32(data[88:92], 0); return data },
		},
		{
			name:   "segment count",
			change: func(data []byte) []byte { binary.LittleEndian.PutUint32(data[92:96], 0); return data },
		},
		{
			name:   "segment span",
			change: func(data []byte) []byte { binary.LittleEndian.PutUint32(data[96:100], 1); return data },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := test.change(append([]byte(nil), valid...))
			checksumRestartFile(data)
			if filter, err := decodeWordFilterFile(
				bytes.NewReader(data),
				int64(len(data)),
				identity,
			); err == nil ||
				filter != nil {
				t.Fatalf("invalid file decoded as %v, %v", filter, err)
			}
		})
	}
	if filter, err := decodeWordFilterFile(
		bytes.NewReader(valid),
		int64(len(valid)),
		identity,
	); err != nil ||
		!filter.mayContain(1) {
		t.Fatalf("valid file rejected: %v", err)
	}
	empty := encodeWordFilterFile(identity, &wordFilter{})
	if filter, err := decodeWordFilterFile(
		bytes.NewReader(empty),
		int64(len(empty)),
		identity,
	); err != nil ||
		filter.mayContain(43) {
		t.Fatalf("empty static filter failed: %v", err)
	}
	empty[76] = 1
	checksumRestartFile(empty)
	if _, err := decodeWordFilterFile(
		bytes.NewReader(empty),
		int64(len(empty)),
		identity,
	); err == nil {
		t.Fatal("empty static filter accepted nonzero fuse fields")
	}
}

func TestWordFilterStreamingReadFailures(t *testing.T) {
	identity := wordFilterIdentity{hasGeneration: true}
	static, err := xorfilter.NewBinaryFuse[uint8]([]uint64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	key := uint64(100)
	for static.Contains(key) {
		key++
	}
	valid := encodeWordFilterFile(
		identity,
		&wordFilter{static: static, side: map[uint64]struct{}{key: {}}},
	)
	for _, test := range []struct {
		name   string
		length int
	}{
		{name: "empty", length: 0},
		{name: "header", length: wordFilterFileHeaderSize - 1},
		{name: "fingerprints", length: wordFilterFileHeaderSize + len(static.Fingerprints) - 1},
		{name: "side key", length: wordFilterFileHeaderSize + len(static.Fingerprints) + 7},
		{name: "checksum", length: len(valid) - 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &countedWordFilterReader{reader: bytes.NewReader(valid[:test.length])}
			filter, err := decodeWordFilterFile(reader, int64(len(valid)), identity)
			if filter != nil || (!errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF)) {
				t.Fatalf("short read = %v, %v", filter, err)
			}
		})
	}
	corrupt := append([]byte(nil), valid...)
	corrupt[wordFilterFileHeaderSize] ^= 1
	reader := &countedWordFilterReader{reader: bytes.NewReader(corrupt)}
	if filter, err := decodeWordFilterFile(
		reader,
		int64(len(corrupt)),
		identity,
	); filter != nil || !errors.Is(err, errWordFilterFile) ||
		reader.read != len(corrupt) {
		t.Fatalf("checksum failure = %v, %v, read %d", filter, err, reader.read)
	}
	restored, err := decodeWordFilterFile(bytes.NewReader(valid), int64(len(valid)), identity)
	if err != nil || !restored.mayContain(1) || !restored.mayContain(key) {
		t.Fatalf("valid stream = %v, %v", restored, err)
	}
}

func TestWordFilterStreamsSideKeysInChunks(t *testing.T) {
	identity := wordFilterIdentity{hasGeneration: true}
	keys := make([]uint64, 8192)
	for index := range keys {
		keys[index] = uint64(index + 1)
	}
	static, err := xorfilter.NewBinaryFuse[uint8](keys)
	if err != nil {
		t.Fatal(err)
	}
	side := make(map[uint64]struct{})
	for key := uint64(10000); len(side) < 513; key++ {
		if !static.Contains(key) {
			side[key] = struct{}{}
		}
	}
	data := encodeWordFilterFile(identity, &wordFilter{static: static, side: side})
	reader := &countedWordFilterReader{reader: bytes.NewReader(data)}
	filter, err := decodeWordFilterFile(reader, int64(len(data)), identity)
	if err != nil || len(filter.side) != len(side) || reader.calls != 5 {
		t.Fatalf("side stream = %v, %v, %d reads", filter, err, reader.calls)
	}
	for key := range side {
		if !filter.mayContain(key) {
			t.Fatalf("side key %d was missed", key)
		}
	}
}

func TestWordFilterSegmentsRejectIndexOverflow(t *testing.T) {
	static := &xorfilter.BinaryFuse[uint8]{
		SegmentLength:      1 << 16,
		SegmentLengthMask:  1<<16 - 1,
		SegmentCount:       1<<16 - 3,
		SegmentCountLength: (1<<16 - 3) * (1 << 16),
	}
	if !validWordFilterSegments(static, uint64(math.MaxUint32)-(1<<16)+1) {
		t.Fatal("valid segment geometry was rejected")
	}
	static.SegmentCount++
	static.SegmentCountLength += static.SegmentLength
	if validWordFilterSegments(static, uint64(math.MaxUint32)+1) {
		t.Fatal("segment geometry exceeded uint32 index capacity")
	}
}

func TestWordFilterFileVersionPinsFuseSemantics(t *testing.T) {
	keys := []uint64{1, 2, 3, 7, 11, 42, 99, 1234, 987654321}
	filter, err := xorfilter.NewBinaryFuse[uint8](keys)
	if err != nil {
		t.Fatal(err)
	}
	probes := []uint64{0, 1, 2, 3, 4, 7, 11, 42, 43, 99, 100, 1234, 987654321, ^uint64(0)}
	want := []bool{
		false,
		true,
		true,
		true,
		false,
		true,
		true,
		true,
		false,
		true,
		false,
		true,
		true,
		false,
	}
	encoded := encodeWordFilterFile(wordFilterIdentity{}, &wordFilter{static: filter})
	restored, err := decodeWordFilterFile(
		bytes.NewReader(encoded),
		int64(len(encoded)),
		wordFilterIdentity{hasGeneration: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	for index, probe := range probes {
		if got := restored.mayContain(probe); got != want[index] || got != filter.Contains(probe) {
			t.Fatalf(
				"fuse semantics change requires a new word filter file version: probe %d = %t",
				probe,
				got,
			)
		}
	}
	const expected uint64 = 18345797177250315924
	if actual := xxhash.Sum64(encoded); actual != expected {
		t.Fatalf(
			"fuse semantics change requires a new word filter file version: encoded hash = %d, want %d",
			actual,
			expected,
		)
	}
}
