package searchcore

import "testing"

type resultDomainConstraintExpectation struct {
	name   string
	req    Request
	result Result
	want   bool
}

var resultDomainConstraintExpectations = []resultDomainConstraintExpectation{
	{
		name:   "unconstrained malformed URL",
		result: Result{URL: "://invalid"},
		want:   true,
	},
	{
		name:   "included parent domain",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{URL: "https://docs.example.org/guide"},
		want:   true,
	},
	{
		name:   "included host field",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{Host: "WWW.EXAMPLE.ORG.", URL: "://invalid"},
		want:   true,
	},
	{
		name:   "included fallback host field with port",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{Host: "WWW.EXAMPLE.ORG.:8443", URL: "://invalid"},
		want:   true,
	},
	{
		name:   "included fallback IP address",
		req:    Request{IncludeDomains: []string{"192.0.2.10"}},
		result: Result{Host: "192.0.2.10", URL: "://invalid"},
		want:   true,
	},
	{
		name: "canonical URL host wins over mismatched field",
		req:  Request{IncludeDomains: []string{"allowed.example"}},
		result: Result{
			Host: "blocked.example", URL: "https://allowed.example:8443/result",
		},
		want: true,
	},
	{
		name: "canonical excluded URL host wins over allowed field",
		req:  Request{ExcludeDomains: []string{"blocked.example"}},
		result: Result{
			Host: "allowed.example", URL: "https://blocked.example:8443/result",
		},
		want: false,
	},
	{
		name:   "suffix confusion",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{URL: "https://example.org.evil/guide"},
		want:   false,
	},
	{
		name: "excluded subdomain wins",
		req: Request{
			IncludeDomains: []string{"example.org"},
			ExcludeDomains: []string{"blocked.example.org"},
		},
		result: Result{URL: "https://deep.blocked.example.org/guide"},
		want:   false,
	},
	{
		name:   "exclude only leaves unknown host",
		req:    Request{ExcludeDomains: []string{"blocked.example"}},
		result: Result{URL: "://invalid"},
		want:   true,
	},
	{
		name:   "include requires a host",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{URL: "://invalid"},
		want:   false,
	},
	{
		name:   "malformed fallback authority is not trusted",
		req:    Request{IncludeDomains: []string{"example.org"}},
		result: Result{Host: "example.org/path", URL: "://invalid"},
		want:   false,
	},
}

func TestResultSatisfiesDomainConstraints(t *testing.T) {
	for _, test := range resultDomainConstraintExpectations {
		t.Run(test.name, func(t *testing.T) {
			if got := ResultSatisfiesDomainConstraints(test.req, test.result); got != test.want {
				t.Fatalf("ResultSatisfiesDomainConstraints() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestResultSatisfiesBracketedIPv6DomainConstraint(t *testing.T) {
	result := Result{URL: "https://[2001:db8::1]/reference"}
	if !ResultSatisfiesDomainConstraints(
		Request{IncludeDomains: []string{"[2001:DB8::1]"}},
		result,
	) {
		t.Fatal("bracketed IPv6 constraint rejected matching URL")
	}
	if ResultSatisfiesDomainConstraints(
		Request{ExcludeDomains: []string{"[2001:DB8::1]"}},
		result,
	) {
		t.Fatal("bracketed IPv6 exclusion retained matching URL")
	}
}

func TestDomainConstraintRejectsMalformedURLAndAcceptsIPv6URL(t *testing.T) {
	result := Result{URL: "https://[2001:db8::1]/reference"}
	if ResultSatisfiesDomainConstraints(
		Request{IncludeDomains: []string{"https://[broken"}},
		result,
	) {
		t.Fatal("malformed domain constraint matched")
	}
	if !ResultSatisfiesDomainConstraints(
		Request{IncludeDomains: []string{"https://[2001:DB8::1]/path"}},
		result,
	) {
		t.Fatal("IPv6 URL constraint did not match")
	}
}

func TestResultSatisfiesEquivalentExcludedDomains(t *testing.T) {
	for _, constraint := range []string{"example.org", "WWW.EXAMPLE.ORG", ".example.org", "https://WWW.Example.org:8443/path"} {
		for _, tc := range []struct {
			url  string
			want bool
		}{
			{"https://example.org/", false},
			{"https://www.example.org/", false},
			{"https://docs.example.org/", false},
			{"https://example.org.evil/", true},
			{"https://unrelated.invalid/", true},
		} {
			got := ResultSatisfiesDomainConstraints(
				Request{ExcludeDomains: []string{constraint}},
				Result{URL: tc.url},
			)
			if got != tc.want {
				t.Errorf("constraint %q URL %q = %t, want %t", constraint, tc.url, got, tc.want)
			}
		}
	}
	if ResultSatisfiesDomainConstraints(
		Request{ExcludeDomains: []string{"BÜCHER.example"}},
		Result{URL: "https://xn--bcher-kva.example/"},
	) {
		t.Fatal("IDNA excluded host was retained")
	}
	if ResultSatisfiesDomainConstraints(
		Request{ExcludeDomains: []string{"xn--bcher-kva.example"}},
		Result{URL: "https://a_b.bücher.example/"},
	) {
		t.Fatal("excluded international host with an underscore label was retained")
	}
}

func TestResultSatisfiesExcludedMetadata(t *testing.T) {
	result := Result{
		URL:         "https://docs.example.test/forum/report.pdf",
		ContentType: "application/pdf",
		Language:    "ru",
		Author:      "Jane Writer",
	}
	for _, tc := range []struct {
		name string
		req  Request
		want bool
	}{
		{"url match", Request{ExcludedInURL: []string{"FORUM"}}, false},
		{"url absent", Request{ExcludedInURL: []string{"archive"}}, true},
		{"tld match", Request{ExcludedTLD: []string{".TEST"}}, false},
		{"tld trailing dot", Request{ExcludedTLD: []string{"test."}}, false},
		{"tld absent", Request{ExcludedTLD: []string{"invalid"}}, true},
		{"type match", Request{ExcludedFileTypes: []string{"pdf"}}, false},
		{"type absent", Request{ExcludedFileTypes: []string{"html"}}, true},
		{"language match", Request{ExcludedLanguages: []string{"RU"}}, false},
		{"language absent", Request{ExcludedLanguages: []string{"en"}}, true},
		{"author match", Request{ExcludedAuthors: []string{"WRITER"}}, false},
		{"author absent", Request{ExcludedAuthors: []string{"editor"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResultSatisfiesDomainConstraints(tc.req, result); got != tc.want {
				t.Fatalf("matched = %v, want %v", got, tc.want)
			}
		})
	}
	result.Language = ""
	if !ResultSatisfiesDomainConstraints(Request{ExcludedLanguages: []string{"ru"}}, result) {
		t.Fatal("unknown language was excluded")
	}
}

func TestResponseSatisfyingDomainConstraintsKeepsHonestMaterializedTotal(t *testing.T) {
	response := responseSatisfyingDomainConstraints(
		Request{IncludeDomains: []string{"allowed.example"}},
		Response{
			TotalResults: 2,
			Availability: ResultAvailability{Materialized: 2, Exhausted: true},
			Results: []Result{
				{URL: "https://blocked.example/"},
				{URL: "https://allowed.example/"},
			},
		},
	)
	if response.TotalResults != 1 || response.Availability.Materialized != 1 ||
		!response.Availability.Exhausted || len(response.Results) != 1 ||
		response.Results[0].URL != "https://allowed.example/" {
		t.Fatalf("response = %#v", response)
	}
}

func TestDomainFilterPreservesOrdinaryTotalRelation(t *testing.T) {
	allowed := Result{URL: "https://allowed.example/"}
	blocked := Result{URL: "https://blocked.example/"}
	for _, tc := range []struct {
		name         string
		results      []Result
		wantTotal    int
		unprovenZero bool
	}{
		{"some removed", []Result{allowed, blocked}, 1, false},
		{"none removed", []Result{allowed}, 4, false},
		{"all removed", []Result{blocked}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := Response{
				Results: tc.results, TotalResults: 4,
				Availability: ResultAvailability{Exhausted: true},
			}
			response := responseSatisfyingDomainConstraints(
				Request{IncludeDomains: []string{"allowed.example"}}, input)
			if response.TotalResults != tc.wantTotal || response.Availability.TotalLowerBound ||
				response.UnprovenZero() != tc.unprovenZero {
				t.Fatalf("response = %#v, unproven zero = %t", response, response.UnprovenZero())
			}
		})
	}
}

func TestDomainFilterStartsRelationForExcludedModifier(t *testing.T) {
	request := Request{ExcludedInURL: []string{"blocked"}}
	results := []Result{{URL: "https://blocked.example/"}, {URL: "https://allowed.example/"}}
	for _, tc := range []struct {
		name  string
		input Response
		want  bool
	}{
		{"unseen", Response{Results: results, TotalResults: 4}, true},
		{"complete", Response{Results: results, TotalResults: 2}, false},
		{"existing relation", Response{Results: results, TotalResults: 2, Availability: ResultAvailability{TotalLowerBound: true}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := responseSatisfyingDomainConstraints(request, tc.input)
			if response.TotalResults != 1 || response.Availability.TotalLowerBound != tc.want ||
				response.Availability.Exhausted != tc.input.Availability.Exhausted {
				t.Fatalf("response = %#v", response)
			}
		})
	}
}

func TestDomainFilterStartsRelationForEachExcludedMetadataField(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request Request
		blocked Result
	}{
		{"url", Request{ExcludedInURL: []string{"forum"}}, Result{URL: "https://example.test/forum"}},
		{"tld", Request{ExcludedTLD: []string{"test"}}, Result{URL: "https://blocked.test/"}},
		{"file type", Request{ExcludedFileTypes: []string{"pdf"}}, Result{URL: "https://example.test/file.pdf"}},
		{"language", Request{ExcludedLanguages: []string{"fr"}}, Result{URL: "https://example.test/", Language: "fr"}},
		{"author", Request{ExcludedAuthors: []string{"writer"}}, Result{URL: "https://example.test/", Author: "writer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allowed := Result{URL: "https://allowed.example/"}
			input := Response{Results: []Result{tc.blocked, allowed}, TotalResults: 4}
			filtered := responseSatisfyingDomainConstraints(tc.request, input)
			if len(filtered.Results) != 1 || filtered.Results[0].URL != allowed.URL ||
				filtered.TotalResults != 1 || !filtered.Availability.TotalLowerBound {
				t.Fatalf("filtered = %+v", filtered)
			}
			input.Results = []Result{allowed}
			unchanged := responseSatisfyingDomainConstraints(tc.request, input)
			if unchanged.TotalResults != input.TotalResults ||
				unchanged.Availability.TotalLowerBound ||
				len(unchanged.Results) != 1 ||
				unchanged.Results[0].URL != allowed.URL {
				t.Fatalf("unchanged = %+v", unchanged)
			}
		})
	}
}

func TestDomainFilterDistinguishesNegativeSiteFromDomainExclusion(t *testing.T) {
	blocked := Result{URL: "https://blocked.example/"}
	allowed := Result{URL: "https://allowed.example/"}
	for _, tc := range []struct {
		name      string
		request   Request
		results   []Result
		total     int
		wantTotal int
		wantLower bool
	}{
		{"negative site with unseen rows", Request{Query: "amber -site:blocked.example"}, []Result{blocked, allowed}, 4, 1, true},
		{"negative site complete", Request{Query: "amber -site:blocked.example"}, []Result{blocked, allowed}, 2, 1, false},
		{"negative site accepts row", Request{Query: "amber -site:blocked.example"}, []Result{allowed}, 4, 4, false},
		{"ordinary domain exclusion", Request{Query: "amber", ExcludeDomains: []string{"blocked.example"}}, []Result{blocked, allowed}, 4, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := RequestWithParsedQuery(tc.request)
			response := responseSatisfyingDomainConstraints(request, Response{
				Results: tc.results, TotalResults: tc.total,
				Availability: ResultAvailability{Exhausted: true},
			})
			if response.TotalResults != tc.wantTotal ||
				response.Availability.TotalLowerBound != tc.wantLower ||
				!response.Availability.Exhausted ||
				response.UnprovenZero() {
				t.Fatalf(
					"total=%d lower=%t exhausted=%t unproven zero=%t",
					response.TotalResults,
					response.Availability.TotalLowerBound,
					response.Availability.Exhausted,
					response.UnprovenZero(),
				)
			}
		})
	}
}

func TestResponseSatisfyingDomainConstraintsPreservesAcceptedResponse(t *testing.T) {
	response := Response{
		TotalResults: 1,
		Availability: ResultAvailability{Materialized: 1, Exhausted: true},
		Results:      []Result{{URL: "https://allowed.example/"}},
	}
	got := responseSatisfyingDomainConstraints(
		Request{IncludeDomains: []string{"allowed.example"}},
		response,
	)
	if got.TotalResults != response.TotalResults ||
		got.Availability != response.Availability ||
		len(got.Results) != len(response.Results) ||
		got.Results[0].URL != response.Results[0].URL {
		t.Fatalf("response = %#v", got)
	}
}
