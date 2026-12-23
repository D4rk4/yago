package rwi

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type BorrowedPostingIndex interface {
	ScanWordBorrowed(
		ctx context.Context,
		word yagomodel.Hash,
		visit func(ScannedPosting) (bool, error),
	) error
}

type ScannedPosting struct {
	stored  vault.BorrowedValue[yagomodel.RWIPosting]
	entry   yagomodel.RWIPosting
	decoded bool
}

func (p ScannedPosting) Appearance() (BorrowedPostingAppearance, bool) {
	return readBorrowedAppearance(p.stored.Bytes())
}

func (p ScannedPosting) Decode() (yagomodel.RWIPosting, error) {
	if p.decoded {
		return p.entry, nil
	}
	entry, err := p.stored.Decode()
	if err != nil {
		return yagomodel.RWIPosting{}, fmt.Errorf("decode scanned posting: %w", err)
	}
	entry.WordHash = p.entry.WordHash

	return entry, nil
}

func LendPostings(index PostingIndex) BorrowedPostingIndex {
	if lender, ok := index.(BorrowedPostingIndex); ok {
		return lender
	}

	return decodedPostingLender{index: index}
}

type decodedPostingLender struct {
	index PostingIndex
}

func (l decodedPostingLender) ScanWordBorrowed(
	ctx context.Context,
	word yagomodel.Hash,
	visit func(ScannedPosting) (bool, error),
) error {
	if err := l.index.ScanWord(ctx, word, func(entry yagomodel.RWIPosting) (bool, error) {
		return visit(ScannedPosting{entry: entry, decoded: true})
	}); err != nil {
		return fmt.Errorf("lend decoded postings: %w", err)
	}

	return nil
}

func (d postingDirectory) ScanWordBorrowed(
	ctx context.Context,
	word yagomodel.Hash,
	visit func(ScannedPosting) (bool, error),
) error {
	err := d.vault.View(ctx, func(tx *vault.Txn) error {
		return d.postings.ScanBorrowed(
			tx,
			vault.Key(word),
			func(stored vault.BorrowedValue[yagomodel.RWIPosting]) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, fmt.Errorf("context: %w", err)
				}

				return visit(ScannedPosting{
					stored: stored,
					entry:  yagomodel.RWIPosting{WordHash: word},
				})
			},
		)
	})
	if err != nil {
		return fmt.Errorf("scan word postings: %w", err)
	}

	return nil
}
