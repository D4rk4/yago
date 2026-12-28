package searchcore

import (
	"errors"
	"testing"
)

func TestSafeSearchFiltersExplicitAndUntrustedUnknownResults(t *testing.T) {
	inner := stubSearcher{response: Response{TotalResults: 7, Results: []Result{
		{URL: "general", Source: SourceLocal, SafetyRating: SafetyGeneral},
		{URL: "explicit", Source: SourceLocal, SafetyRating: SafetyExplicit},
		{URL: "local-unknown", Source: SourceLocal},
		{URL: "stored-peer-unknown", Source: SourceLocal, Origin: ContentOriginPeer},
		{URL: "remote-unknown", Source: SourceRemote},
		{URL: "web-unknown", Source: SourceWeb},
		{URL: "remote-general", Source: SourceRemote, SafetyRating: SafetyGeneral},
		{
			URL: "stored-peer-general", Source: SourceLocal, Origin: ContentOriginPeer,
			SafetyRating: SafetyGeneral,
		},
		{URL: "invalid-remote", Source: SourceRemote, SafetyRating: SafetyRating(99)},
	}}}
	response, err := NewSafeSearchSearcher(inner).Search(
		t.Context(),
		Request{SafeSearch: true, ContentDomain: ContentDomainText},
	)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if got := urls(response.Results); len(got) != 4 || got[0] != "general" ||
		got[1] != "local-unknown" || got[2] != "remote-general" ||
		got[3] != "stored-peer-general" || response.TotalResults != 4 || !response.Request.SafeSearch {
		t.Fatalf("response = %#v", response)
	}
}

func TestSafeSearchFiltersUnknownImageAndCanBeDisabled(t *testing.T) {
	inner := stubSearcher{response: Response{TotalResults: 2, Results: []Result{
		{URL: "unknown", Source: SourceLocal},
		{URL: "general", Source: SourceLocal, SafetyRating: SafetyGeneral},
	}}}
	strict, err := NewSafeSearchSearcher(inner).Search(
		t.Context(),
		Request{SafeSearch: true, ContentDomain: ContentDomainImage},
	)
	if err != nil || len(strict.Results) != 1 || strict.Results[0].URL != "general" {
		t.Fatalf("strict image response = %#v/%v", strict, err)
	}
	byResult, err := NewSafeSearchSearcher(stubSearcher{response: Response{Results: []Result{{
		URL: "image", Source: SourceLocal, ContentDomain: ContentDomainImage,
	}}}}).Search(t.Context(), Request{SafeSearch: true})
	if err != nil || len(byResult.Results) != 0 {
		t.Fatalf("result-domain response = %#v/%v", byResult, err)
	}
	disabled, err := NewSafeSearchSearcher(inner).Search(t.Context(), Request{})
	if err != nil || len(disabled.Results) != 2 || disabled.TotalResults != 2 {
		t.Fatalf("disabled response = %#v/%v", disabled, err)
	}
}

func TestSafeSearchPreservesTotalRelation(t *testing.T) {
	safe := Result{URL: "safe", SafetyRating: SafetyGeneral}
	explicit := Result{URL: "explicit", SafetyRating: SafetyExplicit}
	for _, tc := range []struct {
		name         string
		results      []Result
		request      Request
		lowerBound   bool
		wantTotal    int
		unprovenZero bool
	}{
		{"some removed", []Result{safe, explicit}, Request{SafeSearch: true}, false, 1, false},
		{"none removed", []Result{safe}, Request{SafeSearch: true}, false, 4, false},
		{"all removed", []Result{explicit}, Request{SafeSearch: true}, false, 0, false},
		{"condition retains relation", []Result{safe, explicit}, Request{SafeSearch: true, RequiredPhrases: []string{"amber lantern"}}, true, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := Response{
				Results: tc.results, TotalResults: 4,
				Availability: ResultAvailability{Exhausted: true, TotalLowerBound: tc.lowerBound},
			}
			response, err := NewSafeSearchSearcher(
				stubSearcher{response: input},
			).Search(t.Context(), tc.request)
			if err != nil || response.TotalResults != tc.wantTotal ||
				response.Availability.TotalLowerBound != tc.lowerBound ||
				response.UnprovenZero() != tc.unprovenZero {
				t.Fatalf(
					"response = %#v, unproven zero = %t, error = %v",
					response,
					response.UnprovenZero(),
					err,
				)
			}
		})
	}
}

func TestSafeSearchPropagatesInnerError(t *testing.T) {
	if _, err := NewSafeSearchSearcher(stubSearcher{err: errors.New("failed")}).Search(
		t.Context(),
		Request{SafeSearch: true},
	); err == nil {
		t.Fatal("expected inner error")
	}
}
