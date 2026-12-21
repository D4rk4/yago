package searchremote

import (
	"strings"
	"time"

	"github.com/D4rk4/yago/yagomodel"
)

const (
	peerRowDateLayout     = "20060102"
	peerRowDateFutureSkew = 24 * time.Hour
)

func peerRowDate(row yagomodel.URIMetadataRow, now time.Time) string {
	date, err := time.Parse(
		peerRowDateLayout,
		strings.TrimSpace(row.Properties[yagomodel.ColModDate]),
	)
	if err != nil || date.After(now.Add(peerRowDateFutureSkew)) {
		return ""
	}

	return date.Format(peerRowDateLayout)
}
