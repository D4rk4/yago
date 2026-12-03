package crawlresults

import (
	"maps"
	"slices"

	"github.com/D4rk4/yago/yagomodel"
)

func ownedIngestMetadata(rows []yagomodel.URIMetadataRow) []yagomodel.URIMetadataRow {
	owned := slices.Clone(rows)
	for index := range owned {
		owned[index].Properties = maps.Clone(owned[index].Properties)
	}
	return owned
}
