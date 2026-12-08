package shardvault

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"slices"

	"github.com/FastFilter/xorfilter"
	"github.com/cespare/xxhash/v2"
)

const (
	wordFilterFileMagic       = "YAGOWF01"
	wordFilterFileVersion     = uint32(1)
	wordFilterFileHeaderSize  = 116
	wordFilterFileTrailerSize = 8
)

var errWordFilterFile = errors.New("invalid word filter file")

type wordFilterIdentity struct {
	bucket        uint64
	width         uint64
	device        uint64
	inode         uint64
	transaction   uint64
	modified      int64
	generation    [16]byte
	hasGeneration bool
}

func encodeWordFilterFile(identity wordFilterIdentity, filter *wordFilter) []byte {
	var static xorfilter.BinaryFuse[uint8]
	if filter.static != nil {
		static = *filter.static
	}
	side := make([]uint64, 0, len(filter.side))
	for key := range filter.side {
		if filter.static == nil || !filter.static.Contains(key) {
			side = append(side, key)
		}
	}
	slices.Sort(side)
	data := make(
		[]byte,
		0,
		wordFilterFileHeaderSize+len(static.Fingerprints)+len(side)*8+wordFilterFileTrailerSize,
	)
	data = append(data, wordFilterFileMagic...)
	data = binary.LittleEndian.AppendUint32(data, wordFilterFileVersion)
	data = binary.LittleEndian.AppendUint64(data, identity.bucket)
	data = binary.LittleEndian.AppendUint64(data, identity.width)
	data = binary.LittleEndian.AppendUint64(data, identity.device)
	data = binary.LittleEndian.AppendUint64(data, identity.inode)
	data = binary.LittleEndian.AppendUint64(data, identity.transaction)
	data, _ = binary.Append(data, binary.LittleEndian, identity.modified)
	data = append(data, identity.generation[:]...)
	data = binary.LittleEndian.AppendUint64(data, static.Seed)
	data = binary.LittleEndian.AppendUint32(data, static.SegmentLength)
	data = binary.LittleEndian.AppendUint32(data, static.SegmentLengthMask)
	data = binary.LittleEndian.AppendUint32(data, static.SegmentCount)
	data = binary.LittleEndian.AppendUint32(data, static.SegmentCountLength)
	data = binary.LittleEndian.AppendUint64(data, uint64(len(static.Fingerprints)))
	data = binary.LittleEndian.AppendUint64(data, uint64(len(side)))
	data = append(data, static.Fingerprints...)
	for _, key := range side {
		data = binary.LittleEndian.AppendUint64(data, key)
	}
	return binary.LittleEndian.AppendUint64(data, xxhash.Sum64(data))
}

var errWordFilterIdentity = errors.New("word filter identity mismatch")

func decodeWordFilterFile(
	reader io.Reader,
	size int64,
	current wordFilterIdentity,
) (*wordFilter, error) {
	var header [wordFilterFileHeaderSize]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, fmt.Errorf("read word filter header: %w", err)
	}
	static, fingerprints, sideKeys, err := decodeWordFilterHeader(header[:], size, current)
	if err != nil {
		return nil, err
	}
	digest := xxhash.New()
	_, _ = digest.Write(header[:])
	body := io.TeeReader(reader, digest)
	filter := &wordFilter{side: make(map[uint64]struct{}, sideKeys)}
	if fingerprints > 0 {
		static.Fingerprints = make([]byte, fingerprints)
		if _, err := io.ReadFull(body, static.Fingerprints); err != nil {
			return nil, fmt.Errorf("read word filter fingerprints: %w", err)
		}
		filter.static = static
	}
	var keys [4096]byte
	for sideKeys > 0 {
		count := min(sideKeys, uint64(len(keys)/8))
		chunk := keys[:count*8]
		if _, err := io.ReadFull(body, chunk); err != nil {
			return nil, fmt.Errorf("read word filter side keys: %w", err)
		}
		for offset := 0; offset < len(chunk); offset += 8 {
			filter.side[binary.LittleEndian.Uint64(chunk[offset:offset+8])] = struct{}{}
		}
		sideKeys -= count
	}
	var trailer [wordFilterFileTrailerSize]byte
	if _, err := io.ReadFull(reader, trailer[:]); err != nil {
		return nil, fmt.Errorf("read word filter checksum: %w", err)
	}
	if binary.LittleEndian.Uint64(trailer[:]) != digest.Sum64() {
		return nil, errWordFilterFile
	}
	return filter, nil
}

func decodeWordFilterHeader(
	header []byte, size int64, current wordFilterIdentity,
) (*xorfilter.BinaryFuse[uint8], uint64, uint64, error) {
	if string(header[:8]) != wordFilterFileMagic ||
		binary.LittleEndian.Uint32(header[8:12]) != wordFilterFileVersion {
		return nil, 0, 0, errWordFilterFile
	}
	identity := wordFilterIdentity{
		bucket:        binary.LittleEndian.Uint64(header[12:20]),
		width:         binary.LittleEndian.Uint64(header[20:28]),
		device:        binary.LittleEndian.Uint64(header[28:36]),
		inode:         binary.LittleEndian.Uint64(header[36:44]),
		transaction:   binary.LittleEndian.Uint64(header[44:52]),
		hasGeneration: true,
	}
	_, _ = binary.Decode(header[52:60], binary.LittleEndian, &identity.modified)
	copy(identity.generation[:], header[60:76])
	if !current.hasGeneration || identity != current {
		return nil, 0, 0, errWordFilterIdentity
	}
	static := &xorfilter.BinaryFuse[uint8]{
		Seed:               binary.LittleEndian.Uint64(header[76:84]),
		SegmentLength:      binary.LittleEndian.Uint32(header[84:88]),
		SegmentLengthMask:  binary.LittleEndian.Uint32(header[88:92]),
		SegmentCount:       binary.LittleEndian.Uint32(header[92:96]),
		SegmentCountLength: binary.LittleEndian.Uint32(header[96:100]),
	}
	fingerprints := binary.LittleEndian.Uint64(header[100:108])
	sideKeys := binary.LittleEndian.Uint64(header[108:116])
	if !validWordFilterSegments(static, fingerprints) || sideKeys > fingerprints/8 ||
		size < wordFilterFileHeaderSize+wordFilterFileTrailerSize {
		return nil, 0, 0, errWordFilterFile
	}
	payload := uint64(size - wordFilterFileHeaderSize - wordFilterFileTrailerSize)
	if fingerprints > payload || (payload-fingerprints)%8 != 0 ||
		sideKeys != (payload-fingerprints)/8 {
		return nil, 0, 0, errWordFilterFile
	}
	return static, fingerprints, sideKeys, nil
}

func validWordFilterSegments(static *xorfilter.BinaryFuse[uint8], fingerprints uint64) bool {
	if fingerprints == 0 {
		return static.Seed == 0 && static.SegmentLength == 0 && static.SegmentLengthMask == 0 &&
			static.SegmentCount == 0 && static.SegmentCountLength == 0
	}
	return fingerprints <= math.MaxUint32 &&
		static.SegmentLength > 0 && bits.OnesCount32(static.SegmentLength) == 1 &&
		static.SegmentLengthMask == static.SegmentLength-1 && static.SegmentCount > 0 &&
		uint64(
			static.SegmentCount,
		)*uint64(
			static.SegmentLength,
		) == uint64(
			static.SegmentCountLength,
		) &&
		uint64(static.SegmentCountLength)+2*uint64(static.SegmentLength) == fingerprints
}
