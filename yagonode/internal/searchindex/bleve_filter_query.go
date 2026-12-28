package searchindex

import (
	"strings"
	"time"

	"github.com/blevesearch/bleve/v2"
	blevequery "github.com/blevesearch/bleve/v2/search/query"

	"github.com/D4rk4/yago/yagonode/internal/filetypeclass"
	"github.com/D4rk4/yago/yagonode/internal/sitehost"
)

func bleveFilterCandidates(req SearchRequest) blevequery.Query {
	filters := bleveFilterLocationCandidates(req)
	if req.Language != "" {
		filters = append(
			filters,
			bleveFilterTerm(bleveFilterLanguageField, bleveFilterFold(req.Language)),
		)
	}
	if req.FileType != "" {
		wanted := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.FileType)), ".")
		if wanted == "" {
			filters = append(filters, bleve.NewMatchNoneQuery())
		} else {
			value := bleveFilterType(wanted)
			filters = append(filters, bleveFilterAny([]blevequery.Query{
				bleveFilterTerm(bleveFilterMIMEField, value),
				bleveFilterTerm(bleveFilterExtensionField, value),
			}))
		}
	}
	switch strings.ToLower(req.ContentDomain) {
	case "image", "audio", "video", "app":
		filters = append(
			filters,
			bleveFilterTerm(bleveFilterContentField, strings.ToLower(req.ContentDomain)),
		)
	}
	if publication := bleveFilterDate(
		bleveFilterPublicationField,
		req.Since,
		req.Until,
		req.MinDate,
		req.MaxDate,
	); publication != nil {
		filters = append(filters, publication)
	}
	if firstSeen := bleveFilterDate(
		bleveFilterFirstSeenField,
		req.MinFirstSeen,
		req.MaxFirstSeen,
		time.Time{},
		time.Time{},
	); firstSeen != nil {
		filters = append(filters, firstSeen)
	}
	if len(filters) == 0 {
		return nil
	}
	return bleve.NewConjunctionQuery(filters...)
}

func bleveFilterLocationCandidates(req SearchRequest) []blevequery.Query {
	var filters []blevequery.Query
	if req.SiteHost != "" {
		equivalents := sitehost.Equivalents(req.SiteHost)
		sites := make([]blevequery.Query, 0, len(equivalents))
		for _, site := range equivalents {
			sites = append(sites, bleveFilterTerm(bleveFilterSiteField, site))
		}
		filters = append(filters, bleveFilterAny(sites))
	}
	if len(req.IncludeDomain) > 0 {
		domains := make([]blevequery.Query, 0, len(req.IncludeDomain))
		for _, domain := range req.IncludeDomain {
			if domain = bleveFilterDomain(domain); domain != "" {
				domains = append(domains, bleveFilterTerm(bleveFilterDomainField, domain))
			}
		}
		filters = append(filters, bleveFilterAny(domains))
	}
	if len(req.ExcludeDomain) > 0 {
		query := bleve.NewBooleanQuery()
		query.AddMust(bleve.NewMatchAllQuery())
		for _, domain := range req.ExcludeDomain {
			if domain = bleveFilterDomain(domain); domain != "" {
				query.AddMustNot(bleveFilterTerm(bleveFilterDomainField, domain))
			}
		}
		filters = append(filters, query)
	}
	return filters
}

func bleveFilterTerm(field, value string) blevequery.Query {
	query := bleve.NewTermQuery(value)
	query.SetField(field)
	return query
}

func bleveFilterAny(queries []blevequery.Query) blevequery.Query {
	if len(queries) == 0 {
		return bleve.NewMatchNoneQuery()
	}
	return bleve.NewDisjunctionQuery(queries...)
}

func bleveFilterHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func bleveFilterDomain(domain string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(domain), "."))
}

func bleveFilterDomainSuffixes(host string) []string {
	host = bleveFilterHost(host)
	var suffixes []string
	for host != "" {
		suffixes = append(suffixes, host)
		_, suffix, found := strings.Cut(host, ".")
		if !found {
			break
		}
		host = suffix
	}
	return suffixes
}

func bleveFilterType(value string) string {
	return filetypeclass.MatchKey(value)
}

func bleveFilterDate(field string, since, until, minimum, maximum time.Time) blevequery.Query {
	for _, bound := range []time.Time{since, until, minimum, maximum} {
		if !bound.IsZero() && bound.Before(time.Unix(-1<<63, 0)) {
			return nil
		}
	}
	lower := bleveFilterDateLower(since, minimum)
	upper := bleveFilterDateUpper(until, maximum)
	if lower == nil && upper == nil {
		return nil
	}
	inclusive := true
	query := bleve.NewNumericRangeInclusiveQuery(lower, upper, &inclusive, &inclusive)
	query.SetField(field)
	return query
}

func bleveFilterDateLower(since, minimum time.Time) *float64 {
	var lower *float64
	for _, bound := range []time.Time{since, minimum} {
		if !bound.IsZero() {
			value := float64(bound.Unix())
			if lower == nil || value > *lower {
				lower = &value
			}
		}
	}
	return lower
}

func bleveFilterDateUpper(until, maximum time.Time) *float64 {
	var upper *float64
	for _, bound := range []time.Time{until, maximum} {
		if !bound.IsZero() {
			value := float64(bound.Unix())
			if upper == nil || value < *upper {
				upper = &value
			}
		}
	}
	return upper
}
