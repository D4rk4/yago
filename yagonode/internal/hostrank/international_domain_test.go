package hostrank

import "testing"

func TestRegistrableDomainGivesOneNameToBothSpellings(t *testing.T) {
	for rawURL, want := range map[string]string{
		"https://shop.bücher.example/a":        "xn--bcher-kva.example",
		"https://shop.xn--bcher-kva.example/a": "xn--bcher-kva.example",
		"https://Bücher.example./a":            "xn--bcher-kva.example",
		"https://shop.example/a":               "shop.example",
	} {
		if got := RegistrableDomain(rawURL); got != want {
			t.Errorf("RegistrableDomain(%q) = %q, want %q", rawURL, got, want)
		}
	}
}

func TestTrustedInternationalDomainRaisesTheSameSite(t *testing.T) {
	citations := []Citation{
		{
			SourceURL:  "https://xn--bcher-kva.example/a",
			TargetURL:  "https://other.example/a",
			Confidence: 1,
		},
		{
			SourceURL:  "https://other.example/a",
			TargetURL:  "https://xn--bcher-kva.example/a",
			Confidence: 1,
		},
	}
	for _, trusted := range []string{"bücher.example", "xn--bcher-kva.example"} {
		table, err := ComputeDomainAuthority(t.Context(), citations, DomainOptions{
			TrustedDomains: []string{trusted}, TrustBlend: 0.5,
		})
		if err != nil {
			t.Fatal(err)
		}
		if site, other := table.Rank(
			"xn--bcher-kva.example",
		), table.Rank(
			"other.example",
		); site <= other {
			t.Errorf("trusted %q: site rank %v is not above %v", trusted, site, other)
		}
	}
}
