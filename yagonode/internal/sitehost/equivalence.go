package sitehost

import (
	"net/netip"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

var internationalName = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.StrictDomainName(false),
)

func Under(host, constraint string) bool {
	host = DomainName(host)
	constraint = DomainConstraint(constraint)

	return host != "" && constraint != "" &&
		(host == constraint || strings.HasSuffix(host, "."+constraint))
}

func DomainName(value string) string {
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if strings.Contains(value, ":") {
		if address, err := netip.ParseAddr(value); err == nil {
			return address.String()
		}
	}
	if strings.IndexFunc(value, func(symbol rune) bool { return symbol > unicode.MaxASCII }) < 0 {
		return value
	}
	if ascii, err := internationalName.ToASCII(value); err == nil {
		return ascii
	}

	return value
}

func DomainConstraint(value string) string {
	return DomainName(strings.Trim(strings.TrimSpace(value), "."))
}

func Matches(host string, constraint string) bool {
	host = DomainName(host)
	if host == "" {
		return false
	}
	for _, equivalent := range Equivalents(constraint) {
		if host == equivalent {
			return true
		}
	}

	return false
}

func Equivalents(constraint string) []string {
	constraint = DomainConstraint(constraint)
	if constraint == "" {
		return nil
	}
	if strings.HasPrefix(constraint, "www.") {
		return []string{constraint, strings.TrimPrefix(constraint, "www.")}
	}

	return []string{constraint, "www." + constraint}
}
