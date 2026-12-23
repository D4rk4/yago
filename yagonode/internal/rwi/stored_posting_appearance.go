package rwi

import (
	"encoding/binary"
	"math"

	"github.com/D4rk4/yago/yagomodel"
)

type BorrowedPostingAppearance struct {
	URLHash          []byte
	Language         []byte
	ContentKind      byte
	ContentKindKnown bool
	Flags            yagomodel.Bitfield
}

var requiredAppearanceColumns = uint32(1)<<storedPostingColumnIndex[yagomodel.ColURLHash] |
	uint32(1)<<storedPostingColumnIndex[yagomodel.ColHitCount] |
	uint32(1)<<storedPostingColumnIndex[yagomodel.ColTextPosition]

type unreadStoredPosting []byte

func readBorrowedAppearance(stored []byte) (BorrowedPostingAppearance, bool) {
	var appearance BorrowedPostingAppearance
	if len(stored) <= storedPostingMaskBytes || stored[0] != storedPostingFormatV1 {
		return appearance, false
	}
	mask := binary.LittleEndian.Uint32(stored[1:])
	if mask&requiredAppearanceColumns != requiredAppearanceColumns {
		return appearance, false
	}
	unread := unreadStoredPosting(stored[1+storedPostingMaskBytes:])
	for position, column := range storedPostingColumns {
		if mask&(1<<uint(position)) != 0 && !unread.readColumn(column, &appearance) {
			return appearance, false
		}
	}

	return appearance, unread.skipUnnamedExtras() &&
		yagomodel.Hash(appearance.URLHash).Valid()
}

func (unread *unreadStoredPosting) readColumn(
	column string,
	appearance *BorrowedPostingAppearance,
) bool {
	var intact bool
	switch column {
	case yagomodel.ColURLHash:
		appearance.URLHash, intact = unread.take(yagomodel.HashLength)
	case yagomodel.ColLanguage:
		appearance.Language, intact = unread.lengthPrefixed()
	case yagomodel.ColFlags:
		var flags []byte
		flags, intact = unread.lengthPrefixed()
		if len(flags) > 0 {
			appearance.Flags = flags
		}
	case yagomodel.ColDocType:
		number, read := unread.number()
		if !read || number > math.MaxUint8 {
			return false
		}
		appearance.ContentKind, appearance.ContentKindKnown = byte(number), true
		intact = true
	default:
		_, intact = unread.number()
	}

	return intact
}

func (unread *unreadStoredPosting) skipUnnamedExtras() bool {
	count, intact := unread.number()
	if !intact {
		return false
	}
	for range count {
		key, keyIntact := unread.lengthPrefixed()
		_, valueIntact := unread.lengthPrefixed()
		_, namesColumn := storedPostingColumnIndex[string(key)]
		if namesColumn || !keyIntact || !valueIntact {
			return false
		}
	}

	return true
}

func (unread *unreadStoredPosting) take(length uint64) ([]byte, bool) {
	if length > uint64(len(*unread)) {
		return nil, false
	}
	taken := (*unread)[:length]
	*unread = (*unread)[length:]

	return taken, true
}

func (unread *unreadStoredPosting) number() (uint64, bool) {
	value, read := binary.Uvarint(*unread)
	if read <= 0 {
		return 0, false
	}
	*unread = (*unread)[read:]

	return value, true
}

func (unread *unreadStoredPosting) lengthPrefixed() ([]byte, bool) {
	length, intact := unread.number()
	if !intact {
		return nil, false
	}

	return unread.take(length)
}
