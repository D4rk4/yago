package sitehost

import (
	"strings"

	"golang.org/x/net/idna"
)

func Under(host, constraint string) bool {
	host = domainName(host)
	constraint = domainName(strings.TrimLeft(constraint, "."))

	return host != "" && constraint != "" &&
		(host == constraint || strings.HasSuffix(host, "."+constraint))
}

func domainName(value string) string {
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	if ascii, err := idna.Lookup.ToASCII(value); err == nil {
		return ascii
	}

	return value
}

func Matches(host string, constraint string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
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
	constraint = strings.ToLower(strings.Trim(strings.TrimSpace(constraint), "."))
	if constraint == "" {
		return nil
	}
	if strings.HasPrefix(constraint, "www.") {
		return []string{constraint, strings.TrimPrefix(constraint, "www.")}
	}

	return []string{constraint, "www." + constraint}
}
