package yagonode

import (
	"context"
	"crypto/x509"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchremote"
	"github.com/D4rk4/yago/yagoproto"
)

type tlsTestPeerSource struct {
	seed yagomodel.Seed
}

func (s tlsTestPeerSource) SearchTargetPeers(context.Context) []yagomodel.Seed {
	return []yagomodel.Seed{s.seed}
}

func TestUntrustedPeerCertificateFallsBackToHTTP(t *testing.T) {
	var secureConnections, secureRequests, plainRequests atomic.Int64
	secure := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			secureRequests.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			secureConnections.Add(1)
		}
	}
	secure.StartTLS()
	t.Cleanup(secure.Close)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainRequests.Add(1)
		message := yagoproto.SearchResponse{}.Encode()
		yagoproto.InjectResponseHeader(message, "1.940", 42)
		w.Header().Set("Content-Type", "text/plain")
		http.ServeContent(w, r, "search.txt", time.Time{}, strings.NewReader(message.Encode()))
	}))
	t.Cleanup(plain.Close)

	peer := helloRosterSeed(t, "tls-test-peer", "127.0.0.1")
	peer.Port = yagomodel.Some(yagomodel.Port(plain.Listener.Addr().(*net.TCPAddr).Port))
	peer.PortSSL = yagomodel.Some(yagomodel.Port(secure.Listener.Addr().(*net.TCPAddr).Port))
	peer.Version = yagomodel.Some(yagomodel.YaCyVersion("1.941"))
	peer.Flags = yagomodel.Some(yagomodel.ZeroFlags().
		Set(yagomodel.FlagAcceptRemoteIndex, true).
		Set(yagomodel.FlagSSLAvailable, true))
	peer.RWICount = yagomodel.Some(1)

	_, client := nodePeerClients(nodeConfig{PeerHTTPSPreferred: true}, &http.Client{})
	transport := client.Transport.(userAgentTransport).next.(*http.Transport)
	transport.DialContext = (&net.Dialer{}).DialContext
	t.Cleanup(transport.CloseIdleConnections)
	response, err := searchremote.NewSearcher(searchremote.Config{
		Client: client, NetworkName: "freeworld", Peers: tlsTestPeerSource{seed: peer},
		PreferHTTPS: true, MaxPeers: 1, Redundancy: 1,
	}).Search(t.Context(), searchcore.Request{
		Terms: []string{"example"}, Source: searchcore.SourceGlobal, Limit: 10,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if secureConnections.Load() == 0 || secureRequests.Load() != 0 || plainRequests.Load() == 0 ||
		len(response.PartialFailures) != 0 {
		t.Fatalf(
			"HTTPS connections = %d, HTTPS requests = %d, HTTP requests = %d, failures = %v",
			secureConnections.Load(),
			secureRequests.Load(),
			plainRequests.Load(),
			response.PartialFailures,
		)
	}
}

type peerCertificateCase struct {
	name       string
	trust      bool
	wrongHost  bool
	wantReject bool
}

func TestPreferredPeerClientsVerifyCertificates(t *testing.T) {
	var requests atomic.Int64
	origin := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	origin.Config.ErrorLog = log.New(io.Discard, "", 0)
	origin.StartTLS()
	t.Cleanup(origin.Close)

	for _, kind := range []string{"seedlist", "peer"} {
		for _, test := range []peerCertificateCase{
			{name: "untrusted", wantReject: true},
			{name: "wrong hostname", trust: true, wrongHost: true, wantReject: true},
			{name: "trusted", trust: true},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				checkPeerCertificate(t, origin, &requests, kind, test)
			})
		}
	}
}

func checkPeerCertificate(
	t *testing.T,
	origin *httptest.Server,
	requests *atomic.Int64,
	kind string,
	test peerCertificateCase,
) {
	t.Helper()
	seedlist, peer := nodePeerClients(nodeConfig{PeerHTTPSPreferred: true}, &http.Client{})
	client := peer
	if kind == "seedlist" {
		client = seedlist
	}
	transport := client.Transport.(userAgentTransport).next.(*http.Transport)
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
	}
	if test.trust {
		roots := x509.NewCertPool()
		roots.AddCert(origin.Certificate())
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.RootCAs = roots
	}
	t.Cleanup(transport.CloseIdleConnections)

	target := origin.URL
	if test.wrongHost {
		target = "https://wrong.example.invalid/"
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := requests.Load()
	resp, err := client.Do(req)
	if err != nil {
		if !test.wantReject {
			t.Fatalf("trusted request: %v", err)
		}
		if requests.Load() != before {
			t.Fatal("rejected TLS request reached the origin")
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if test.wantReject {
		t.Fatalf("invalid certificate accepted: status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusNoContent || requests.Load() != before+1 {
		t.Fatalf(
			"trusted request status = %d, origin requests = %d",
			resp.StatusCode,
			requests.Load()-before,
		)
	}
}
