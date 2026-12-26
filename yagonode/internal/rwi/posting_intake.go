package rwi

import (
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type postingIntake struct {
	vault             *vault.Vault
	postings          *vault.Collection[yagomodel.RWIPosting]
	observers         postingObservers
	urls              urlmeta.URLDirectory
	pauseMilliseconds int
}
