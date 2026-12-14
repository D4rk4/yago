package crawllease

import "time"

func (r *GrantRegistry) LeaseTimeToLive() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.leaseTimeToLive
}
