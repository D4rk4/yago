package searchcore

import (
	"context"
	"errors"
	"fmt"
)

var errFederatedSearchUnavailable = errors.New("federated search unavailable")

const (
	federatedLocalSearchFailed  = "local search failed"
	federatedRemoteSearchFailed = "remote search failed"
)

type federatedSearcher struct {
	local  Searcher
	remote Searcher
}

// searchOutcome carries one branch's answer across the fan-out channel.
type searchOutcome struct {
	resp Response
	err  error
}

func NewFederatedSearcher(local Searcher, remote Searcher) Searcher {
	return federatedSearcher{local: local, remote: remote}
}

func (s federatedSearcher) Search(ctx context.Context, req Request) (Response, error) {
	if req.Source != SourceGlobal || s.remote == nil {
		return s.searchLocal(ctx, req)
	}

	window := requestWindow(req)
	remoteOutcome := make(chan searchOutcome, 1)
	go func() {
		resp, err := s.remote.Search(ctx, window)
		remoteOutcome <- searchOutcome{resp: resp, err: err}
	}()
	localResp, localErr := s.local.Search(ctx, window)
	remote, remoteReady := awaitRemoteOutcome(ctx, remoteOutcome, localResp)
	if !remoteReady {
		remote.err = context.Cause(ctx)
	}
	if localErr != nil {
		localResp = federatedBranchFailure(
			localResp,
			PartialFailureSourceLocalSearch,
			federatedLocalSearchFailed,
			localErr,
		)
	}
	remoteResp := remote.resp
	if remote.err != nil {
		remoteResp = federatedBranchFailure(
			remoteResp,
			PartialFailureSourceRemoteYaCy,
			federatedRemoteSearchFailed,
			remote.err,
		)
	}
	localResp = responseSatisfyingDomainConstraints(req, localResp)
	remoteResp = responseSatisfyingDomainConstraints(req, remoteResp)

	merged := fuseFederatedOrigins(localResp.Results, remoteResp.Results, req.FirstSeenBounded())

	total := federatedBranchTotal(
		localResp,
		localErr,
	) + federatedBranchTotal(
		remoteResp,
		remote.err,
	)
	lowerBound := localResp.Availability.TotalLowerBound || remoteResp.Availability.TotalLowerBound
	if lowerBound {
		total = max(
			len(merged),
			federatedBranchTotal(localResp, localErr),
			federatedBranchTotal(remoteResp, remote.err),
		)
		if HasVisibleQueryConditions(req) {
			total = federatedBranchTotal(localResp, localErr)
		}
	}
	response := Response{
		Request:         req,
		TotalResults:    total,
		Availability:    ResultAvailability{TotalLowerBound: lowerBound},
		Results:         offsetResults(merged, req.Offset, rankingResultLimit(req)),
		PartialFailures: append(localResp.PartialFailures, remoteResp.PartialFailures...),
		Facets:          localResp.Facets,
	}
	if len(merged) > 0 {
		return response, nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return response, fmt.Errorf("federated search: %w", cause)
	}
	if localErr != nil {
		return response, errFederatedSearchUnavailable
	}

	return response, nil
}

func (s federatedSearcher) searchLocal(ctx context.Context, req Request) (Response, error) {
	resp, err := s.local.Search(ctx, req)
	if err == nil {
		return resp, nil
	}
	resp = federatedBranchFailure(
		resp,
		PartialFailureSourceLocalSearch,
		federatedLocalSearchFailed,
		err,
	)
	resp.Request = req
	if len(resp.Results) > 0 {
		return resp, nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return resp, fmt.Errorf("federated search: %w", cause)
	}

	return resp, errFederatedSearchUnavailable
}

func requestWindow(req Request) Request {
	window := req
	window.Offset = 0
	window.Limit = req.Offset + req.Limit
	if window.Limit <= 0 {
		window.Limit = DefaultPublicLimit
	}

	return window
}

func resultIdentity(result Result) string {
	if result.URLHash != "" {
		return "hash:" + result.URLHash
	}

	return "url:" + result.URL
}

func offsetResults(results []Result, offset int, limit int) []Result {
	if offset >= len(results) {
		return nil
	}
	end := offset + limit
	if end > len(results) {
		end = len(results)
	}

	return results[offset:end]
}
