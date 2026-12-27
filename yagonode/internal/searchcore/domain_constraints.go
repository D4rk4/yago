package searchcore

import (
	"net/netip"
	"net/url"
	"strings"

	"golang.org/x/net/idna"

	"github.com/D4rk4/yago/yagonode/internal/filetypeclass"
	"github.com/D4rk4/yago/yagonode/internal/sitehost"
)

func ResultSatisfiesDomainConstraints(req Request, result Result) bool {
	host := normalizedDomainHost(result)
	if !resultSatisfiesExcludedMetadata(req, result, host) {
		return false
	}
	for _, domain := range req.ExcludeDomains {
		if hostSatisfiesDomain(host, excludedDomainConstraint(domain)) {
			return false
		}
	}
	if len(req.IncludeDomains) == 0 {
		return true
	}
	for _, domain := range req.IncludeDomains {
		if hostSatisfiesDomain(host, domain) {
			return true
		}
	}

	return false
}

func resultSatisfiesExcludedMetadata(req Request, result Result, host string) bool {
	for _, value := range req.ExcludedInURL {
		if value != "" && strings.Contains(strings.ToLower(result.URL), strings.ToLower(value)) {
			return false
		}
	}
	for _, value := range req.ExcludedTLD {
		if value != "" && sitehost.Under(host, value) {
			return false
		}
	}
	return resultSatisfiesExcludedAttributes(req, result)
}

func resultSatisfiesExcludedAttributes(req Request, result Result) bool {
	for _, value := range req.ExcludedFileTypes {
		if value != "" && filetypeclass.Matches(result.URL, result.ContentType, value) {
			return false
		}
	}
	for _, value := range req.ExcludedLanguages {
		if value != "" && strings.EqualFold(result.Language, value) {
			return false
		}
	}
	return resultSatisfiesExcludedAuthors(req.ExcludedAuthors, result.Author)
}

func resultSatisfiesExcludedAuthors(authors []string, author string) bool {
	for _, value := range authors {
		if value != "" && strings.Contains(strings.ToLower(author), strings.ToLower(value)) {
			return false
		}
	}
	return true
}

func hasExcludedMetadataModifier(req Request) bool {
	return len(req.ExcludedInURL) > 0 || len(req.ExcludedTLD) > 0 ||
		len(req.ExcludedFileTypes) > 0 || len(req.ExcludedLanguages) > 0 ||
		len(req.ExcludedAuthors) > 0
}

func hasExcludedQueryModifier(req Request) bool {
	return hasExcludedMetadataModifier(req) ||
		len(ParseTextQuery(req.SubmittedText()).ExcludedDomains) > 0
}

func responseSatisfyingDomainConstraints(req Request, response Response) Response {
	if len(req.IncludeDomains) == 0 && len(req.ExcludeDomains) == 0 &&
		!hasExcludedMetadataModifier(req) {
		return response
	}
	results := make([]Result, 0, len(response.Results))
	for _, result := range response.Results {
		if ResultSatisfiesDomainConstraints(req, result) {
			results = append(results, result)
		}
	}
	if len(results) == len(response.Results) {
		return response
	}
	if response.TotalResults > len(response.Results) && hasExcludedQueryModifier(req) {
		response.Availability.TotalLowerBound = true
	}
	response.Results = results
	response.TotalResults = len(results)
	response.Availability.Materialized = len(results)

	return response
}

func normalizedDomainHost(result Result) string {
	parsed, err := url.Parse(result.URL)
	if err == nil {
		if host := normalizedDomainName(parsed.Hostname()); host != "" {
			return host
		}
	}

	return normalizedDomainAuthority(result.Host)
}

func normalizedDomainAuthority(value string) string {
	value = strings.TrimSpace(value)
	if address, err := netip.ParseAddr(value); err == nil {
		return strings.ToLower(address.String())
	}
	parsed, err := url.Parse("//" + value)
	if err != nil || parsed.User != nil || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return ""
	}

	return normalizedDomainName(parsed.Hostname())
}

func normalizedDomainName(value string) string {
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if ascii, err := idna.Lookup.ToASCII(value); err == nil {
		return ascii
	}

	return value
}

func hostSatisfiesDomain(host, domain string) bool {
	domain = normalizedDomainConstraint(domain)

	return host != "" && domain != "" &&
		(host == domain || strings.HasSuffix(host, "."+domain))
}

func excludedDomainConstraint(domain string) string {
	return strings.TrimPrefix(normalizeDomainConstraint(domain), "www.")
}

func normalizedDomainConstraint(domain string) string {
	return normalizeDomainConstraint(domain)
}

func normalizeDomainConstraint(domain string) string {
	domain = strings.TrimSpace(domain)
	if address, err := netip.ParseAddr(strings.Trim(domain, "[]")); err == nil {
		return address.String()
	}
	if strings.Contains(domain, "://") {
		parsed, err := url.Parse(domain)
		if err != nil {
			return ""
		}
		domain = parsed.Hostname()
	} else {
		domain = strings.SplitN(domain, "/", 2)[0]
		if parsed, err := url.Parse("//" + domain); err == nil && parsed.Hostname() != "" {
			domain = parsed.Hostname()
		}
	}
	domain = strings.TrimPrefix(strings.Trim(domain, "."), "*.")
	if address, err := netip.ParseAddr(strings.Trim(domain, "[]")); err == nil {
		return address.String()
	}

	return normalizedDomainName(domain)
}
