package rwi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"slices"
	"time"

	"github.com/D4rk4/yago/yagomodel"
)

const (
	postingJournalVersion      = 1
	postingJournalChunkWords   = 128
	postingJournalStaleReserve = 4096
	postingJournalMaximumYears = 9999
)

type postingJournalPhase uint8

const (
	postingJournalPending postingJournalPhase = iota
	postingJournalStalePrepared
	postingJournalApplying
	postingJournalCompleted
)

type postingJournalEntry struct {
	Revision PostingJournalRevision
	Phase    postingJournalPhase
	Offset   int
	Stale    []yagomodel.Hash
}

type postingJournalRecord struct {
	Revisions []postingJournalEntry
}

type postingJournalDecoded struct {
	record     postingJournalRecord
	bytes      int
	firstEntry int
	chunkEnd   int
}

type postingJournalStorageCodec struct {
	limits postingJournalLimits
}

func (c postingJournalStorageCodec) Encode(decoded postingJournalDecoded) ([]byte, error) {
	return postingJournalCodec(c).Encode(decoded.record)
}

func (c postingJournalStorageCodec) Decode(raw []byte) (postingJournalDecoded, error) {
	return postingJournalCodec(c).decode(raw)
}

type postingJournalCodec struct {
	limits postingJournalLimits
}

func (c postingJournalCodec) Encode(record postingJournalRecord) ([]byte, error) {
	if len(record.Revisions) == 0 || len(record.Revisions) > c.limits.revisions {
		return nil, fmt.Errorf("%w: revision count", ErrPostingJournalMalformed)
	}
	var output bytes.Buffer
	output.WriteByte(postingJournalVersion)
	writeUvarint(&output, uint64(len(record.Revisions)))
	var owner yagomodel.Hash
	latest := make(map[[32]byte]PostingJournalIdentity)
	incomplete := false
	for _, entry := range record.Revisions {
		if incomplete && entry.Phase != postingJournalPending {
			return nil, fmt.Errorf("%w: phase order", ErrPostingJournalMalformed)
		}
		if entry.Phase != postingJournalCompleted {
			incomplete = true
		}
		if err := validatePostingJournalEntry(entry, c.limits.identityBytes); err != nil {
			return nil, err
		}
		if owner == "" {
			owner = entry.Revision.Identity.Owner
		} else if owner != entry.Revision.Identity.Owner {
			return nil, fmt.Errorf("%w: mixed owners", ErrPostingJournalMalformed)
		}
		if err := validatePostingJournalOrder(latest, entry.Revision.Identity); err != nil {
			return nil, err
		}
		if err := encodePostingJournalEntry(&output, entry, c.limits.recordBytes); err != nil {
			return nil, err
		}
	}
	return output.Bytes(), nil
}

func (c postingJournalCodec) Decode(raw []byte) (postingJournalRecord, error) {
	decoded, err := c.decode(raw)
	return decoded.record, err
}

func (c postingJournalCodec) decode(raw []byte) (postingJournalDecoded, error) {
	reader, count, err := c.recordReader(raw)
	if err != nil {
		return postingJournalDecoded{}, err
	}
	record := postingJournalRecord{Revisions: make([]postingJournalEntry, 0, count)}
	var owner yagomodel.Hash
	var firstEntry, chunkEnd int
	latest := make(map[[32]byte]PostingJournalIdentity)
	incomplete := false
	for index := range count {
		start := reader.Len()
		entry, end, err := decodePostingJournalEntry(reader, c.limits)
		if err != nil {
			return postingJournalDecoded{}, err
		}
		if index == 0 {
			firstEntry = start - reader.Len()
		}
		if !incomplete && entry.Phase != postingJournalCompleted {
			chunkEnd = end
			incomplete = true
		}
		if owner != "" && owner != entry.Revision.Identity.Owner {
			return postingJournalDecoded{}, fmt.Errorf(
				"%w: mixed owners",
				ErrPostingJournalMalformed,
			)
		}
		owner = entry.Revision.Identity.Owner
		if err := validatePostingJournalOrder(latest, entry.Revision.Identity); err != nil {
			return postingJournalDecoded{}, err
		}
		record.Revisions = append(record.Revisions, entry)
	}
	if reader.Len() != 0 {
		return postingJournalDecoded{}, fmt.Errorf(
			"%w: trailing record data",
			ErrPostingJournalMalformed,
		)
	}
	canonical, err := c.Encode(record)
	if err != nil || !bytes.Equal(canonical, raw) {
		return postingJournalDecoded{}, fmt.Errorf(
			"%w: noncanonical record",
			ErrPostingJournalMalformed,
		)
	}
	return postingJournalDecoded{
		record:     record,
		bytes:      len(raw),
		firstEntry: firstEntry,
		chunkEnd:   chunkEnd,
	}, nil
}

func (c postingJournalCodec) recordReader(raw []byte) (*bytes.Reader, int, error) {
	if len(raw) > c.limits.recordBytes {
		return nil, 0, fmt.Errorf("%w: record size", ErrPostingJournalMalformed)
	}
	reader := bytes.NewReader(raw)
	version, err := reader.ReadByte()
	if err != nil || version != postingJournalVersion {
		return nil, 0, fmt.Errorf("%w: record version", ErrPostingJournalMalformed)
	}
	count, err := readPostingJournalCount(reader, c.limits.revisions)
	if err != nil || count == 0 {
		return nil, 0, fmt.Errorf("%w: revision count", ErrPostingJournalMalformed)
	}
	return reader, count, nil
}

func validatePostingJournalOrder(
	latest map[[32]byte]PostingJournalIdentity,
	identity PostingJournalIdentity,
) error {
	if previous, found := latest[identity.Source]; found &&
		comparePostingJournalObservations(identity, previous) <= 0 {
		return fmt.Errorf("%w: revision order", ErrPostingJournalMalformed)
	}
	latest[identity.Source] = identity
	return nil
}

func validatePostingJournalEntry(entry postingJournalEntry, identityLimit int) error {
	identity := entry.Revision.Identity
	if !identity.Owner.Valid() || identity.ObservationID == "" {
		return fmt.Errorf("%w: observation identity", ErrPostingJournalMalformed)
	}
	if len(identity.ObservationID) > identityLimit {
		return fmt.Errorf("%w: observation identity size", ErrPostingJournalIneligible)
	}
	observedYear := identity.ObservedAt.UTC().Year()
	if observedYear < 1 || observedYear > postingJournalMaximumYears {
		return fmt.Errorf("%w: observation time", ErrPostingJournalMalformed)
	}
	if err := validatePostingJournalProgress(entry); err != nil {
		return err
	}
	for _, word := range entry.Stale {
		if !word.Valid() {
			return fmt.Errorf("%w: stale word", ErrPostingJournalMalformed)
		}
	}
	for _, posting := range entry.Revision.Postings {
		owner, err := posting.URLHash()
		if !posting.WordHash.Valid() || err != nil || owner.Hash() != identity.Owner {
			return fmt.Errorf("%w: posting identity", ErrPostingJournalMalformed)
		}
	}
	return nil
}

func validatePostingJournalProgress(entry postingJournalEntry) error {
	if entry.Phase > postingJournalCompleted || entry.Offset < 0 ||
		entry.Offset > len(entry.Revision.Postings) {
		return fmt.Errorf("%w: revision progress", ErrPostingJournalMalformed)
	}
	if len(entry.Stale) > postingJournalChunkWords ||
		(entry.Phase != postingJournalStalePrepared && len(entry.Stale) != 0) ||
		(entry.Phase == postingJournalStalePrepared && len(entry.Stale) == 0) {
		return fmt.Errorf("%w: stale words", ErrPostingJournalMalformed)
	}
	if (entry.Phase <= postingJournalStalePrepared && entry.Offset != 0) ||
		(entry.Phase == postingJournalCompleted && entry.Offset != len(entry.Revision.Postings)) {
		return fmt.Errorf("%w: revision progress", ErrPostingJournalMalformed)
	}
	return nil
}

func encodePostingJournalEntry(output *bytes.Buffer, entry postingJournalEntry, maximum int) error {
	identity := entry.Revision.Identity
	output.Write(identity.Source[:])
	output.WriteString(identity.Owner.String())
	var seconds [8]byte
	_, _ = binary.Encode(seconds[:], binary.BigEndian, identity.ObservedAt.Unix())
	output.Write(seconds[:])
	writeUvarint(output, uint64(max(identity.ObservedAt.Nanosecond(), 0)))
	if err := writePostingJournalBytes(output, identity.ObservationID, maximum); err != nil {
		return err
	}
	output.Write(entry.Revision.Fingerprint[:])
	output.WriteByte(byte(entry.Phase))
	writeUvarint(output, uint64(max(entry.Offset, 0)))
	writeUvarint(output, uint64(len(entry.Stale)))
	for _, word := range entry.Stale {
		output.WriteString(word.String())
	}
	writeUvarint(output, uint64(len(entry.Revision.Postings)))
	for _, posting := range entry.Revision.Postings {
		start := output.Len()
		if err := encodePostingJournalPosting(output, posting, maximum); err != nil {
			return err
		}
		if output.Len()-start > postingJournalChunkBytes {
			return fmt.Errorf("%w: posting size", ErrPostingJournalIneligible)
		}
	}
	if output.Len() > maximum {
		return fmt.Errorf("%w: record size", ErrPostingJournalIneligible)
	}
	return nil
}

func encodePostingJournalPosting(
	output *bytes.Buffer,
	posting yagomodel.RWIPosting,
	maximum int,
) error {
	output.WriteString(posting.WordHash.String())
	writeUvarint(output, uint64(len(posting.Properties))+1)
	if len(posting.Properties) > (maximum-output.Len())/2 {
		return fmt.Errorf("%w: record size", ErrPostingJournalIneligible)
	}
	keys := make([]string, 0, len(posting.Properties))
	for key := range posting.Properties {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if err := writePostingJournalBytes(output, key, maximum); err != nil {
			return err
		}
		if err := writePostingJournalBytes(output, posting.Properties[key], maximum); err != nil {
			return err
		}
	}
	return nil
}

func writePostingJournalBytes(output *bytes.Buffer, value string, maximum int) error {
	var prefix [binary.MaxVarintLen64]byte
	prefixLength := binary.PutUvarint(prefix[:], uint64(len(value)))
	if len(value) > maximum-output.Len()-prefixLength {
		return fmt.Errorf("%w: record size", ErrPostingJournalIneligible)
	}
	output.Write(prefix[:prefixLength])
	output.WriteString(value)
	return nil
}

func decodePostingJournalEntry(
	reader *bytes.Reader,
	limits postingJournalLimits,
) (postingJournalEntry, int, error) {
	var entry postingJournalEntry
	identity := &entry.Revision.Identity
	if _, err := io.ReadFull(reader, identity.Source[:]); err != nil {
		return entry, 0, fmt.Errorf("%w: source identity: %w", ErrPostingJournalMalformed, err)
	}
	owner, err := readPostingJournalHash(reader)
	if err != nil {
		return entry, 0, err
	}
	identity.Owner = owner
	var seconds [8]byte
	if _, err := io.ReadFull(reader, seconds[:]); err != nil {
		return entry, 0, fmt.Errorf("%w: observation time: %w", ErrPostingJournalMalformed, err)
	}
	nanos, err := binary.ReadUvarint(reader)
	if err != nil || nanos >= 1e9 {
		return entry, 0, fmt.Errorf("%w: observation nanoseconds", ErrPostingJournalMalformed)
	}
	var unixSeconds int64
	_, _ = binary.Decode(seconds[:], binary.BigEndian, &unixSeconds)
	identity.ObservedAt = time.Unix(unixSeconds, int64(nanos)).UTC()
	id, err := readPostingJournalBytes(reader, limits.identityBytes)
	if err != nil {
		return entry, 0, err
	}
	identity.ObservationID = id
	if _, err := io.ReadFull(reader, entry.Revision.Fingerprint[:]); err != nil {
		return entry, 0, fmt.Errorf("%w: payload fingerprint: %w", ErrPostingJournalMalformed, err)
	}
	phase, err := reader.ReadByte()
	if err != nil {
		return entry, 0, fmt.Errorf("%w: revision phase: %w", ErrPostingJournalMalformed, err)
	}
	entry.Phase = postingJournalPhase(phase)
	offset, err := binary.ReadUvarint(reader)
	if err != nil || offset > math.MaxInt {
		return entry, 0, fmt.Errorf("%w: revision offset", ErrPostingJournalMalformed)
	}
	entry.Offset = int(offset)
	entry.Stale, err = decodePostingJournalStale(reader)
	if err != nil {
		return entry, 0, err
	}
	var end int
	entry.Revision.Postings, end, err = decodePostingJournalPostings(reader, entry.Offset)
	if err != nil {
		return entry, 0, err
	}
	if err := validatePostingJournalEntry(entry, limits.identityBytes); err != nil {
		return entry, 0, err
	}
	return entry, end, nil
}

func decodePostingJournalStale(reader *bytes.Reader) ([]yagomodel.Hash, error) {
	count, err := readPostingJournalCount(reader, postingJournalChunkWords)
	if err != nil {
		return nil, err
	}
	var words []yagomodel.Hash
	if count > 0 {
		words = make([]yagomodel.Hash, 0, count)
	}
	for range count {
		word, err := readPostingJournalHash(reader)
		if err != nil {
			return nil, err
		}
		words = append(words, word)
	}
	return words, nil
}

func decodePostingJournalPostings(
	reader *bytes.Reader,
	offset int,
) ([]yagomodel.RWIPosting, int, error) {
	count, err := readPostingJournalCount(reader, reader.Len()/yagomodel.HashLength)
	if err != nil {
		return nil, 0, err
	}
	var postings []yagomodel.RWIPosting
	end, chunkBytes := offset, 0
	for index := range count {
		start := reader.Len()
		posting, err := decodePostingJournalPosting(reader)
		if err != nil {
			return nil, 0, err
		}
		size := start - reader.Len()
		if index == end && end-offset < postingJournalChunkWords &&
			size <= postingJournalChunkBytes-chunkBytes {
			end++
			chunkBytes += size
		}
		postings = append(postings, posting)
	}
	return postings, end, nil
}

func decodePostingJournalPosting(reader *bytes.Reader) (yagomodel.RWIPosting, error) {
	word, err := readPostingJournalHash(reader)
	if err != nil {
		return yagomodel.RWIPosting{}, err
	}
	count, err := readPostingJournalCount(reader, reader.Len()+1)
	if err != nil {
		return yagomodel.RWIPosting{}, err
	}
	posting := yagomodel.RWIPosting{WordHash: word}
	if count == 0 {
		return posting, nil
	}
	posting.Properties = make(map[string]string)
	var previous string
	for index := 1; index < count; index++ {
		key, err := readPostingJournalBytes(reader, reader.Len())
		if err != nil {
			return posting, err
		}
		if index > 1 && key <= previous {
			return posting, fmt.Errorf("%w: property order", ErrPostingJournalMalformed)
		}
		value, err := readPostingJournalBytes(reader, reader.Len())
		if err != nil {
			return posting, err
		}
		posting.Properties[key] = value
		previous = key
	}
	return posting, nil
}

func readPostingJournalHash(reader *bytes.Reader) (yagomodel.Hash, error) {
	var data [yagomodel.HashLength]byte
	if _, err := io.ReadFull(reader, data[:]); err != nil {
		return "", fmt.Errorf("%w: hash: %w", ErrPostingJournalMalformed, err)
	}
	hash, err := yagomodel.ParseHash(string(data[:]))
	if err != nil {
		return "", fmt.Errorf("%w: hash: %w", ErrPostingJournalMalformed, err)
	}
	return hash, nil
}

func readPostingJournalCount(reader *bytes.Reader, maximum int) (int, error) {
	count, err := binary.ReadUvarint(reader)
	if err != nil || count > math.MaxInt || maximum < 0 || count > uint64(maximum) {
		return 0, fmt.Errorf("%w: item count", ErrPostingJournalMalformed)
	}
	return int(count), nil
}

func readPostingJournalBytes(reader *bytes.Reader, maximum int) (string, error) {
	length, err := binary.ReadUvarint(reader)
	remaining := reader.Len()
	if err != nil || length > math.MaxInt || maximum < 0 || remaining < 0 ||
		length > uint64(maximum) || length > uint64(remaining) {
		return "", fmt.Errorf("%w: field size", ErrPostingJournalMalformed)
	}
	raw := make([]byte, int(length))
	_, _ = reader.Read(raw)
	return string(raw), nil
}
