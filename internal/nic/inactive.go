package nic

import (
	"sync"
	"time"
)

// Inactive is a network adapter that is there but cannot carry traffic
// yet, so the window can say what to do about it.
type Inactive struct {
	Name string `json:"name"`
	Label
	// Reason: "not-connected" (Wi-Fi on but not joined to a network) or
	// "no-address" (connected, but it got no usable address: DHCP failed).
	Reason string `json:"reason"`
}

var inactiveCache struct {
	sync.Mutex
	at   time.Time
	list []Inactive
}

// InactiveAdapters lists physical adapters that are present but unusable.
// It is cheap to call often: the answer is kept for a few seconds.
func InactiveAdapters() []Inactive {
	inactiveCache.Lock()
	defer inactiveCache.Unlock()
	if inactiveCache.list != nil && time.Since(inactiveCache.at) < 5*time.Second {
		return inactiveCache.list
	}
	l := platformInactive()
	if l == nil {
		l = []Inactive{}
	}
	inactiveCache.list, inactiveCache.at = l, time.Now()
	return l
}
