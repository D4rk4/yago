package peeradmission

import (
	"context"
	"log/slog"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/httpguard"
	"github.com/D4rk4/yago/yagonode/internal/nodeidentity"
	"github.com/D4rk4/yago/yagonode/internal/peerwire"
	"github.com/D4rk4/yago/yagoproto"
)

type callerReachabilityProbe interface {
	ReachableCaller(
		ctx context.Context,
		caller yagomodel.Seed,
		self yagomodel.Hash,
		networkName string,
		answered yagomodel.Optional[peerwire.Endpoint],
	) (yagomodel.Seed, yagomodel.Optional[peerwire.Endpoint])
}

type ReachableRoster interface {
	AnsweredEndpoints
	FreshestPeers(ctx context.Context, limit int) []yagomodel.Seed
	ObserveCaller(ctx context.Context, caller yagomodel.Seed, classification yagomodel.PeerType)
}

const (
	callerObservationTimeout = time.Second
	maximumHelloKnownPeers   = 100
)

type helloEndpoint struct {
	identity     nodeidentity.Identity
	status       RuntimeStatus
	probe        callerReachabilityProbe
	reachability ReachableRoster
	news         NewsIntake
}

func (e helloEndpoint) Serve(
	ctx context.Context,
	req yagoproto.HelloRequest,
) (yagoproto.HelloResponse, error) {
	resp := yagoproto.HelloResponse{
		YourIP:   httpguard.RemoteAddr(ctx),
		YourType: yagomodel.PeerVirgin,
	}
	defer func() {
		slog.DebugContext(ctx, "hello served", slog.Int("seedCount", len(resp.Seeds)))
	}()

	if !e.identity.Authenticates(
		req.NetworkName,
		req.NetworkNamePresent,
		req.Key,
		req.Iam,
		req.MagicMD5,
	) {
		return resp, nil
	}

	self := e.status.SelfSeed(ctx)
	caller, observable := observableHelloCaller(ctx, req.Seed)
	var answered yagomodel.Optional[peerwire.Endpoint]
	caller, resp.YourType, answered = e.classifyCaller(ctx, self, caller, observable)
	if resp.YourType == yagomodel.PeerVirgin {
		return resp, nil
	}
	if observable {
		observationContext, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			callerObservationTimeout,
		)
		e.observeClassifiedCaller(observationContext, caller, resp.YourType, answered)
		cancel()
		e.acceptCallerNews(ctx, caller, resp.YourType)
	}
	resp.Seeds = append(
		[]yagomodel.Seed{self},
		e.knownPeers(ctx, req.Count)...,
	)

	return resp, nil
}

func (e helloEndpoint) acceptCallerNews(
	ctx context.Context,
	caller yagomodel.Seed,
	callerType yagomodel.PeerType,
) {
	if e.news == nil || callerType == yagomodel.PeerVirgin {
		return
	}
	if attachment := caller.Properties()[yagomodel.SeedNews]; attachment != "" {
		e.news.AcceptNewsAttachment(ctx, attachment)
	}
}

func (e helloEndpoint) classifyCaller(
	ctx context.Context,
	self yagomodel.Seed,
	caller yagomodel.Seed,
	observable bool,
) (yagomodel.Seed, yagomodel.PeerType, yagomodel.Optional[peerwire.Endpoint]) {
	unanswered := yagomodel.None[peerwire.Endpoint]()
	if samePeerIdentity(caller, self) {
		return caller, yagomodel.PeerVirgin, unanswered
	}

	if !observable {
		return caller, yagomodel.PeerJunior, unanswered
	}

	verifiedCaller, answered := e.probe.ReachableCaller(
		ctx,
		caller,
		self.Hash,
		e.status.NetworkName(ctx),
		e.answeredCallerEndpoint(ctx, caller.Hash),
	)
	if !answered.Present() {
		return caller, yagomodel.PeerJunior, unanswered
	}
	if peerType, known := caller.PeerType.Get(); known && peerType == yagomodel.PeerPrincipal {
		return verifiedCaller, yagomodel.PeerPrincipal, answered
	}

	return verifiedCaller, yagomodel.PeerSenior, answered
}

func samePeerIdentity(caller, self yagomodel.Seed) bool {
	return caller.Hash == self.Hash
}

func (e helloEndpoint) knownPeers(ctx context.Context, count int) []yagomodel.Seed {
	if count <= 0 {
		return nil
	}
	limit := min(count, maximumHelloKnownPeers)
	known := e.reachability.FreshestPeers(ctx, limit)

	return known[:min(limit, len(known))]
}
