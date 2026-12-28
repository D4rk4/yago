package searchlocal

import (
	"context"
	"errors"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

func candidateFailureCause(err error) searchcore.FailureCause {
	if errors.Is(err, searchindex.ErrCompleteSearchBudgetExceeded) &&
		!errors.Is(err, context.DeadlineExceeded) {
		return searchcore.FailureCauseBudget
	}

	return searchcore.FailureCauseFor(err)
}
