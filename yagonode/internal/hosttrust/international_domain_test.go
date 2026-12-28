package hosttrust

import (
	"slices"
	"testing"
)

func TestTrustPolicyStoresOneNameForAnInternationalDomain(t *testing.T) {
	catalog, _ := openCatalog(t)
	policy := Policy{Blend: 0.5, Domains: []string{"bücher.example", "xn--bcher-kva.example"}}
	if err := catalog.Replace(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	want := []string{"xn--bcher-kva.example"}
	if got := catalog.Current().Domains; !slices.Equal(got, want) {
		t.Fatalf("domains = %v, want %v", got, want)
	}
	policy.Domains = []string{"bü cher.example"}
	if err := catalog.Replace(t.Context(), policy); err == nil {
		t.Fatal("an invalid international domain was accepted")
	}
	if got := catalog.Current().Domains; !slices.Equal(got, want) {
		t.Fatalf("domains after the refusal = %v, want %v", got, want)
	}
}
