package crawllease

import (
	"testing"
	"time"
)

func TestGrantRegistryRecordsLatestLeaseTimeToLive(t *testing.T) {
	registry := newGrantRegistry(t.Context(), 1, time.Now, false)
	if timeToLive := registry.LeaseTimeToLive(); timeToLive != 0 {
		t.Fatalf("time-to-live before renewal = %s, want 0", timeToLive)
	}
	registry.Renew(time.Now(), 2*time.Minute, nil, nil)
	registry.Renew(time.Now(), 90*time.Second, nil, nil)
	if timeToLive := registry.LeaseTimeToLive(); timeToLive != 90*time.Second {
		t.Fatalf("time-to-live = %s, want the latest renewal", timeToLive)
	}
}
