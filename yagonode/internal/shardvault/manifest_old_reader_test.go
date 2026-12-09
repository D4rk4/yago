package shardvault

import (
	"context"
	"encoding/json"
	"fmt"
	"math/bits"
	"path/filepath"
	"testing"
)

type baselineManifest443cf535 struct {
	Version int `json:"version"`
	Shards  int `json:"shards"`
	Level   int `json:"level"`
	Split   int `json:"split"`
}

func parseBaselineManifest443cf535(path string, raw []byte) (layoutManifest, error) {
	corrupt := func(detail string) error {
		return fmt.Errorf("corrupt shard manifest at %s: %s", path, detail)
	}
	var doc baselineManifest443cf535
	if err := json.Unmarshal(raw, &doc); err != nil {
		return layoutManifest{}, fmt.Errorf("corrupt shard manifest at %s: %w", path, err)
	}
	switch doc.Version {
	case 1:
		level, err := exactBaselineLog2(doc.Shards)
		if err != nil {
			return layoutManifest{}, corrupt(err.Error())
		}

		return layoutManifest{Level: level, Split: 0}, nil
	case 2:
		if doc.Level < 0 || doc.Split < 0 || doc.Split >= 1<<doc.Level {
			return layoutManifest{}, corrupt(fmt.Sprintf("level %d split %d", doc.Level, doc.Split))
		}

		return layoutManifest{Level: doc.Level, Split: doc.Split}, nil
	default:
		return layoutManifest{}, corrupt(fmt.Sprintf("unknown version %d", doc.Version))
	}
}

func exactBaselineLog2(n int) (int, error) {
	if n <= 0 || n&(n-1) != 0 {
		return 0, fmt.Errorf("shard count %d is not a positive power of two", n)
	}

	return bits.TrailingZeros(uint(n)), nil
}

func TestManifestFormatExactOldReader(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want layoutManifest
	}{
		{name: "version 1", raw: `{"version":1,"shards":8}`, want: layoutManifest{Level: 3}},
		{name: "version 2", raw: `{"version":2,"level":3,"split":2}`, want: layoutManifest{Level: 3, Split: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseBaselineManifest443cf535("manifest", []byte(tc.raw))
			if err != nil || got != tc.want {
				t.Fatalf("old reader = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	dir := filepath.Join(t.TempDir(), "vault")
	created, err := openEngine(dir, 1<<20)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	path := filepath.Join(dir, manifestName)
	if _, err := parseBaselineManifest443cf535("manifest", readManifestBytes(t, path)); err == nil {
		t.Fatal("old reader accepted new manifest")
	}
	if grew, err := created.SplitStep(context.Background()); err != nil || !grew {
		t.Fatalf("split = %t, %v", grew, err)
	}
	if _, err := parseBaselineManifest443cf535("manifest", readManifestBytes(t, path)); err == nil {
		t.Fatal("old reader accepted split manifest")
	}
	if err := created.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}
