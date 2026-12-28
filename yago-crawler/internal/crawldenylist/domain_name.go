package crawldenylist

import (
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

var internationalName = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.StrictDomainName(false),
)

func domainName(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if address, err := netip.ParseAddr(host); err == nil {
		return address.String()
	}
	if ascii, err := internationalName.ToASCII(host); err == nil {
		return ascii
	}

	return host
}
