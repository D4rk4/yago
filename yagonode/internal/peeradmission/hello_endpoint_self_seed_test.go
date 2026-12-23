package peeradmission

import (
	"context"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/peerwire"
)

type countingSelfStatus struct {
	stubStatus
	builds int
}

func (s *countingSelfStatus) SelfSeed(ctx context.Context) yagomodel.Seed {
	s.builds++

	return s.stubStatus.SelfSeed(ctx)
}

type selfHashProbe struct {
	stubProbe
	selves []yagomodel.Hash
}

func (p *selfHashProbe) ReachableCaller(
	ctx context.Context,
	caller yagomodel.Seed,
	self yagomodel.Hash,
	networkName string,
	answered yagomodel.Optional[peerwire.Endpoint],
) (yagomodel.Seed, yagomodel.Optional[peerwire.Endpoint]) {
	p.selves = append(p.selves, self)

	return p.stubProbe.ReachableCaller(ctx, caller, self, networkName, answered)
}

type selfSeedHello struct {
	name       string
	caller     string
	address    string
	callerType yagomodel.PeerType
	seeds      int
	probes     int
}

func TestHelloBuildsTheSelfSeedOnce(t *testing.T) {
	for _, test := range []selfSeedHello{
		{
			name: "observable caller", caller: "caller", address: "10.0.0.1",
			callerType: yagomodel.PeerSenior, seeds: 1, probes: 1,
		},
		{
			name: "caller that is not observable", caller: "caller",
			callerType: yagomodel.PeerJunior, seeds: 1,
		},
		{
			name: "caller with the hash of this node", caller: "self", address: "10.0.0.1",
			callerType: yagomodel.PeerVirgin,
		},
	} {
		t.Run(test.name, func(t *testing.T) { assertOneSelfSeed(t, test) })
	}
}

func assertOneSelfSeed(t *testing.T, test selfSeedHello) {
	t.Helper()
	status := &countingSelfStatus{stubStatus: selfStatus(t)}
	probe := &selfHashProbe{stubProbe: stubProbe{reachable: true}}
	endpoint := newEndpoint(t, probe, &stubReachability{})
	endpoint.status = status

	response, err := endpoint.Serve(
		t.Context(),
		helloRequest("freeworld", callerSeed(t, test.caller, test.address, 8090), 0),
	)
	if err != nil {
		t.Fatal(err)
	}
	if status.builds != 1 {
		t.Fatalf("self seed builds = %d, want 1", status.builds)
	}
	if response.YourType != test.callerType || len(response.Seeds) != test.seeds {
		t.Fatalf("response = type:%q seeds:%d", response.YourType, len(response.Seeds))
	}
	if test.seeds == 1 && response.Seeds[0].Hash != hashFor("self") {
		t.Fatalf("self seed = %q", response.Seeds[0].Hash)
	}
	if len(probe.selves) != test.probes ||
		(test.probes == 1 && probe.selves[0] != hashFor("self")) {
		t.Fatalf("probe self hashes = %v, want %d", probe.selves, test.probes)
	}
}

type recordingNewsForVirginTest struct{ accepted int }

func (r *recordingNewsForVirginTest) AcceptNewsAttachment(
	_ context.Context,
	_ string,
) {
	r.accepted++
}

func TestHelloDoesNotAcceptNewsForAVirginCaller(t *testing.T) {
	caller := callerSeed(t, "caller", "10.0.0.1", 8090)
	caller.Properties()[yagomodel.SeedNews] = "test-news"
	news := &recordingNewsForVirginTest{}
	endpoint := newEndpoint(t, &stubProbe{reachable: true}, &stubReachability{})
	endpoint.news = news

	if _, err := endpoint.Serve(
		t.Context(),
		helloRequest("freeworld", caller, 0),
	); err != nil {
		t.Fatal(err)
	}
	if news.accepted != 0 {
		t.Fatalf("accepted = %d, want 0", news.accepted)
	}
}

func TestHelloDoesNotUpgradeAKnownNonPrincipalCaller(t *testing.T) {
	caller := callerSeed(t, "caller", "10.0.0.1", 8090)
	caller.PeerType = yagomodel.Some(yagomodel.PeerSenior)
	endpoint := newEndpoint(t, &stubProbe{reachable: true}, &stubReachability{})

	response, err := endpoint.Serve(
		t.Context(),
		helloRequest("freeworld", caller, 0),
	)
	if err != nil {
		t.Fatal(err)
	}
	if response.YourType != yagomodel.PeerSenior {
		t.Fatalf("type = %v, want %v", response.YourType, yagomodel.PeerSenior)
	}
}

func TestHelloBuildsNoSelfSeedForAForeignNetwork(t *testing.T) {
	status := &countingSelfStatus{stubStatus: selfStatus(t)}
	endpoint := newEndpoint(t, &stubProbe{reachable: true}, &stubReachability{})
	endpoint.status = status

	if _, err := endpoint.Serve(
		t.Context(),
		helloRequest("otherworld", callerSeed(t, "caller", "10.0.0.1", 8090), 0),
	); err != nil {
		t.Fatal(err)
	}
	if status.builds != 0 {
		t.Fatalf("self seed builds = %d, want 0", status.builds)
	}
}
