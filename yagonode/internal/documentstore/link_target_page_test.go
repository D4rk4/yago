package documentstore

import (
	"errors"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func linkTargetReader(t *testing.T, receiver DocumentReceiver) LinkTargetReader {
	t.Helper()
	reader, ok := receiver.(LinkTargetReader)
	if !ok {
		t.Fatal("document receiver cannot read link targets")
	}

	return reader
}

func TestLinkTargetsFollowEachOtherInKeyOrder(t *testing.T) {
	_, receiver, _ := openPagedDocuments(t)
	replaceAndFinalizeOutboundAnchors(t, receiver, []OutboundAnchorSet{{
		SourceURL: "https://source.example/",
		Anchors: []OutboundAnchor{
			{TargetURL: "https://b.example/", Text: "second", NoFollow: true},
			{TargetURL: "https://a.example/", Text: "first"},
			{TargetURL: "https://c.example/", Text: "third"},
		},
	}})
	reader := linkTargetReader(t, receiver)

	first, err := reader.LinkTargetsAfter(t.Context(), "", 2)
	if err != nil || len(first) != 2 ||
		first[0].URL != "https://a.example/" || first[1].URL != "https://b.example/" ||
		!slices.Equal(first[1].Links, []AnchorText{{
			URL: "https://source.example/", Text: "second", NoFollow: true,
		}}) {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	rest, err := reader.LinkTargetsAfter(t.Context(), first[1].URL, 2)
	if err != nil || len(rest) != 1 || rest[0].URL != "https://c.example/" {
		t.Fatalf("last page = %+v, %v", rest, err)
	}
}

func TestUnreadableLinkTargetKeepsItsPlaceWithoutLinks(t *testing.T) {
	_, receiver, engine := openPagedDocuments(t)
	engine.buckets[inboundAnchorBucket]["https://a.example/"] = []byte("{")
	targets, err := linkTargetReader(t, receiver).LinkTargetsAfter(t.Context(), "", 1)
	if err != nil || len(targets) != 1 || targets[0].URL != "https://a.example/" ||
		targets[0].Links != nil {
		t.Fatalf("targets = %+v, %v", targets, err)
	}
}

func TestLinkTargetReadFailureIsReported(t *testing.T) {
	_, receiver, engine := openPagedDocuments(t)
	engine.pageOverride = &vault.BucketPage{More: true}
	if _, err := linkTargetReader(t, receiver).LinkTargetsAfter(t.Context(), "", 1); err == nil ||
		errors.Is(err, vault.ErrCorruptValue) {
		t.Fatalf("read error = %v", err)
	}
	if engine.interactiveViews.Load() != 0 {
		t.Fatal("link targets were read ahead of searches")
	}
}
