package yagonode

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/D4rk4/yago/yagoegress"
	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/adminui"
	"github.com/D4rk4/yago/yagonode/internal/events"
	"github.com/D4rk4/yago/yagonode/internal/faviconproxy"
	"github.com/D4rk4/yago/yagonode/internal/tavilyapi"
)

const (
	assemblyEgressHost  = "origin.example.com"
	assemblyEgressToken = "test-access-token"
)

type assemblyDNSServer struct {
	address atomic.Value
	lookups atomic.Int64
}

func (s *assemblyDNSServer) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	go s.answer(server)
	return client, nil
}

func (s *assemblyDNSServer) answer(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	var length [2]byte
	if _, err := io.ReadFull(conn, length[:]); err != nil {
		return
	}
	request := make([]byte, binary.BigEndian.Uint16(length[:]))
	if _, err := io.ReadFull(conn, request); err != nil {
		return
	}
	var query dnsmessage.Message
	if err := query.Unpack(request); err != nil || len(query.Questions) != 1 {
		return
	}
	question := query.Questions[0]
	s.lookups.Add(1)
	response := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: query.ID, Response: true, Authoritative: true},
		Questions: query.Questions,
	}
	address := s.address.Load().(netip.Addr)
	if question.Type == dnsmessage.TypeA && address.Is4() {
		response.Answers = []dnsmessage.Resource{
			{
				Header: dnsmessage.ResourceHeader{
					Name:  question.Name,
					Type:  dnsmessage.TypeA,
					Class: dnsmessage.ClassINET,
				},
				Body: &dnsmessage.AResource{A: address.As4()},
			},
		}
	}
	body, err := response.Pack()
	if err != nil {
		return
	}
	binary.BigEndian.PutUint16(length[:], uint16(len(body)))
	_, _ = conn.Write(append(length[:], body...))
}

func installAssemblyResolver(t *testing.T, address netip.Addr) *assemblyDNSServer {
	t.Helper()
	server := &assemblyDNSServer{}
	server.address.Store(address)
	previous := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: server.dial}
	t.Cleanup(func() { net.DefaultResolver = previous })
	return server
}

func assembledExtract(t *testing.T, assembled node, target string) tavilyapi.ExtractResponse {
	t.Helper()
	body, err := json.Marshal(map[string]string{"urls": target, "format": "text"})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		tavilyapi.PathExtract,
		bytes.NewReader(body),
	)
	request.Header.Set("Authorization", "Bearer "+assemblyEgressToken)
	response := httptest.NewRecorder()
	assembled.publicMux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("extract status = %d, body = %s", response.Code, response.Body.String())
	}
	var result tavilyapi.ExtractResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func assembledProxyBody(t *testing.T, assembled node, path string) []byte {
	t.Helper()
	response := httptest.NewRecorder()
	assembled.publicMux.ServeHTTP(
		response,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("proxy status = %d, body = %s", response.Code, response.Body.String())
	}
	return response.Body.Bytes()
}

func observeBlockedDials(client *http.Client) *atomic.Int64 {
	transport := client.Transport.(userAgentTransport).next.(*http.Transport)
	dial := transport.DialContext
	blocked := &atomic.Int64{}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if errors.Is(err, yagoegress.ErrBlocked) {
			blocked.Add(1)
		}
		return conn, err
	}
	return blocked
}

func requireBlockedDial(t *testing.T, blocked *atomic.Int64, previous int64) {
	t.Helper()
	if blocked.Load() <= previous {
		t.Fatal("expected the runtime dial guard to reject a destination")
	}
}

func requireBlockedSeedlist(
	t *testing.T,
	refresh adminui.SeedlistRefreshSource,
	blocked *atomic.Int64,
	target string,
) {
	t.Helper()
	before := blocked.Load()
	if err := refresh.RefreshSeedlist(t.Context(), target); !errors.Is(err, yagoegress.ErrBlocked) {
		t.Fatalf("seedlist error = %v, want blocked", err)
	}
	requireBlockedDial(t, blocked, before)
}

func requireBlockedExtract(t *testing.T, assembled node, blocked *atomic.Int64, target string) {
	t.Helper()
	before := blocked.Load()
	result := assembledExtract(t, assembled, target)
	if len(result.Results) != 0 || len(result.FailedResults) != 1 ||
		result.FailedResults[0].Error != "fetch-on-extract failed" {
		t.Fatalf("extract results = %#v, failures = %#v", result.Results, result.FailedResults)
	}
	requireBlockedDial(t, blocked, before)
}

func requireBlockedProxy(
	t *testing.T,
	assembled node,
	blocked *atomic.Int64,
	path string,
	placeholder []byte,
) {
	t.Helper()
	before := blocked.Load()
	if got := assembledProxyBody(t, assembled, path); !bytes.Equal(got, placeholder) {
		t.Fatal("proxy did not return the placeholder")
	}
	requireBlockedDial(t, blocked, before)
}

func TestAssembledEgressRejectsLoopbackAndIgnoresProxy(t *testing.T) {
	var proxyRequests atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyRequests.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	var forbiddenRequests atomic.Int64
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forbiddenRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(forbidden.Close)
	dns := installAssemblyResolver(t, netip.MustParseAddr("127.0.0.1"))
	_, port, err := net.SplitHostPort(forbidden.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	target := "http://" + net.JoinHostPort(assemblyEgressHost, port) + "/"
	config := testConfig(t)
	config.SearchAPIKey = assemblyEgressToken
	config.SearchRequireAPIKey = false
	config.ExtractFetch.Enabled = true
	config.SeedlistURLs = []string{target}
	client := newRuntimeEgressClient(config)
	blocked := observeBlockedDials(client)
	assembled, err := assembleNode(t.Context(), config, openTestVault(t), client, nodeTelemetry{})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}

	_, refresh := seedImportSources(assembled, config, events.NewRecorder(8))
	requireBlockedSeedlist(t, refresh, blocked, target)
	requireBlockedExtract(t, assembled, blocked, target)
	placeholder := assembledProxyBody(t, assembled, faviconproxy.URLFor("127.0.0.1"))
	requireBlockedProxy(t, assembled, blocked, faviconproxy.URLFor(assemblyEgressHost), placeholder)
	requireBlockedProxy(t, assembled, blocked, faviconproxy.ImageURLFor(target), placeholder)
	if dns.lookups.Load() == 0 {
		t.Fatal("hostname was not resolved")
	}
	if forbiddenRequests.Load() != 0 || proxyRequests.Load() != 0 {
		t.Fatalf(
			"blocked destination requests = %d, proxy requests = %d",
			forbiddenRequests.Load(),
			proxyRequests.Load(),
		)
	}
}

func localPrivateAddress(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("list network addresses: %v", err)
	}
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
			return prefix.Addr().String()
		}
	}
	t.Skip("no private IPv4 interface is available")
	return ""
}

func startAllowedEgressOrigin(
	t *testing.T,
	outbound, redirect string,
	requests *atomic.Int64,
) (*httptest.Server, []byte, string) {
	t.Helper()
	seed := helloRosterSeed(t, "egress-fixture-peer", "192.0.2.2")
	var imageBody bytes.Buffer
	if err := png.Encode(&imageBody, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	imageBytes := imageBody.Bytes()
	origin := httptest.NewUnstartedServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			switch r.URL.Path {
			case "/redirect":
				http.Redirect(w, r, redirect, http.StatusFound)
			case "/seed":
				w.Header().Set("Content-Type", "text/plain")
				http.ServeContent(w, r, "seed.txt", time.Time{}, strings.NewReader(
					yagomodel.EncodeCompactWireForm(seed.String())+"\n"))
			case "/page":
				w.Header().Set("Content-Type", "text/html")
				http.ServeContent(w, r, "page.html", time.Time{}, strings.NewReader(
					"<html><title>Fixture</title><body>Allowed page</body></html>"))
			case "/image", "/favicon.ico":
				w.Header().Set("Content-Type", "image/png")
				http.ServeContent(w, r, "image.png", time.Time{}, bytes.NewReader(imageBytes))
			default:
				http.NotFound(w, r)
			}
		}),
	)
	if err := origin.Listener.Close(); err != nil {
		t.Fatalf("close unused test listener: %v", err)
	}
	listener, err := (&net.ListenConfig{}).Listen(
		t.Context(),
		"tcp",
		net.JoinHostPort(outbound, "0"),
	)
	if err != nil {
		t.Fatalf("listen on private test address: %v", err)
	}
	origin.Listener = listener
	origin.StartTLS()
	t.Cleanup(origin.Close)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return origin, imageBytes, "https://" + net.JoinHostPort(assemblyEgressHost, port)
}

func TestAssembledEgressChecksRedirectsAndDNSChanges(t *testing.T) {
	outbound := localPrivateAddress(t)
	dns := installAssemblyResolver(t, netip.MustParseAddr(outbound))
	var forbiddenRequests atomic.Int64
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forbiddenRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(forbidden.Close)
	var allowedRequests atomic.Int64
	origin, imageBytes, base := startAllowedEgressOrigin(
		t,
		outbound,
		forbidden.URL,
		&allowedRequests,
	)

	config := testConfig(t)
	config.SearchAPIKey = assemblyEgressToken
	config.SearchRequireAPIKey = false
	config.ExtractFetch.Enabled = true
	config.EgressAllowedCIDRs = []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr(outbound), 32)}
	config.SeedlistURLs = []string{base + "/seed", base + "/redirect", base + "/changed"}
	client := newRuntimeEgressClient(config)
	blocked := observeBlockedDials(client)
	transport := client.Transport.(userAgentTransport).next.(*http.Transport)
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	transport.DisableKeepAlives = true
	t.Cleanup(transport.CloseIdleConnections)
	assembled, err := assembleNode(t.Context(), config, openTestVault(t), client, nodeTelemetry{})
	if err != nil {
		t.Fatalf("assemble: %v", err)
	}
	_, refresh := seedImportSources(assembled, config, events.NewRecorder(8))
	if err := refresh.RefreshSeedlist(t.Context(), base+"/seed"); err != nil {
		t.Fatalf("allowed seedlist: %v", err)
	}
	result := assembledExtract(t, assembled, base+"/page")
	if len(result.Results) != 1 || !strings.Contains(result.Results[0].RawContent, "Allowed page") {
		t.Fatalf("allowed extract = %#v", result)
	}
	if got := assembledProxyBody(
		t,
		assembled,
		faviconproxy.ImageURLFor(base+"/image"),
	); !bytes.Equal(
		got,
		imageBytes,
	) {
		t.Fatal("allowed image was not returned")
	}
	placeholder := assembledProxyBody(t, assembled, faviconproxy.URLFor("127.0.0.1"))
	requireBlockedSeedlist(t, refresh, blocked, base+"/redirect")
	requireBlockedExtract(t, assembled, blocked, base+"/redirect")
	requireBlockedProxy(
		t,
		assembled,
		blocked,
		faviconproxy.ImageURLFor(base+"/redirect"),
		placeholder,
	)
	dns.address.Store(netip.MustParseAddr("127.0.0.1"))
	previousRequests := allowedRequests.Load()
	requireBlockedSeedlist(t, refresh, blocked, base+"/changed")
	requireBlockedExtract(t, assembled, blocked, base+"/changed")
	requireBlockedProxy(
		t,
		assembled,
		blocked,
		faviconproxy.ImageURLFor(base+"/changed"),
		placeholder,
	)
	requireBlockedProxy(t, assembled, blocked, faviconproxy.URLFor(assemblyEgressHost), placeholder)
	if allowedRequests.Load() != previousRequests || forbiddenRequests.Load() != 0 {
		t.Fatalf("requests after DNS change = %d, blocked destination requests = %d",
			allowedRequests.Load()-previousRequests, forbiddenRequests.Load())
	}
}
