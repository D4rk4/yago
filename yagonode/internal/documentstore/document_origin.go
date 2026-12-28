package documentstore

import (
	"net"
	"slices"
	"strings"

	"github.com/D4rk4/yago/yagomodel"
)

const (
	ContentOriginPage        = "page"
	ContentOriginPeer        = "peer"
	maximumPeerIdentities    = 64
	maximumPeerIdentityBytes = 256
)

func DocumentOrigin(document Document) string {
	if document.Origin == ContentOriginPeer && len(document.PeerIdentities) == 0 {
		return ""
	}
	if document.Origin != "" {
		return document.Origin
	}
	if !document.FetchedAt.IsZero() || document.ContentType != "" {
		return ContentOriginPage
	}
	return ""
}

func normalizedDocumentOrigin(document Document) Document {
	document.PeerIdentities = boundedPeerIdentities(document.PeerIdentities)
	if document.Origin == ContentOriginPeer && len(document.PeerIdentities) == 0 {
		document.Origin = ""
	}
	return document
}

func sameDocumentOrigin(previous, incoming Document) bool {
	return DocumentOrigin(previous) == DocumentOrigin(incoming) &&
		slices.Equal(previous.PeerIdentities, incoming.PeerIdentities)
}

func boundedPeerIdentities(identities []string) []string {
	var bounded []string
	for _, identity := range identities {
		if len(identity) > maximumPeerIdentityBytes || !stablePeerIdentity(identity) ||
			slices.Contains(bounded, identity) {
			continue
		}
		bounded = append(bounded, identity)
		if len(bounded) == maximumPeerIdentities {
			break
		}
	}
	return bounded
}

func stablePeerIdentity(identity string) bool {
	if value, found := strings.CutPrefix(identity, "hash:"); found {
		_, err := yagomodel.ParseHash(value)
		return err == nil
	}
	address, found := strings.CutPrefix(identity, "address:")
	if !found {
		return false
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	_, hostErr := yagomodel.ParseHost(host)
	_, portErr := yagomodel.ParsePort(port)
	return hostErr == nil && portErr == nil
}
