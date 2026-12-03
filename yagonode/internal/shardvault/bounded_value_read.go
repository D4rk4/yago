package shardvault

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const storedValueEncoderWindow = 4 << 20

func (b *shardBucket) ReadValueWithinSize(key vault.Key, maximumBytes int) ([]byte, bool, error) {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		b.latchReadValueError(err)
		return nil, false, err
	}
	stored := bucket.Get(key)
	if stored == nil {
		return nil, false, nil
	}
	value, err := decodeValueWithinSize(stored, maximumBytes)
	if err != nil {
		b.latchReadValueError(err)
		return nil, true, err
	}

	return value, true, nil
}

func decodeValueWithinSize(stored []byte, maximumBytes int) ([]byte, error) {
	if maximumBytes < 0 {
		return nil, boundedValueCorruption(maximumBytes)
	}
	if len(stored) == 0 {
		return nil, storedValueCorruption(errValueFormat)
	}
	if stored[0] != tagZstd {
		if stored[0] == tagRaw && len(stored) >= 5 && len(stored)-5 > maximumBytes {
			return nil, boundedValueCorruption(maximumBytes)
		}
		return decodeValue(stored)
	}
	if len(stored) == 1 {
		return nil, storedValueCorruption(errValueFormat)
	}
	reader, _ := zstd.NewReader(
		bytes.NewReader(stored[1:]),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecodeBuffersBelow(0),
		zstd.WithDecoderMaxMemory(uint64(max(maximumBytes, storedValueEncoderWindow))),
	)
	defer reader.Close()
	var output bytes.Buffer
	_, err := io.CopyN(&output, reader, int64(maximumBytes))
	if err == nil {
		var extra [1]byte
		var count int
		count, err = reader.Read(extra[:])
		if count > 0 {
			return nil, boundedValueCorruption(maximumBytes)
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, storedValueCorruption(fmt.Errorf("%w: %w", errValueChecksum, err))
	}

	return output.Bytes(), nil
}

func boundedValueCorruption(maximumBytes int) error {
	return fmt.Errorf("%w: value exceeds %d bytes", vault.ErrCorruptValue, maximumBytes)
}
