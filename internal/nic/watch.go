package nic

import "sync"

// The system tells LinkFusion about network changes (an address added or
// removed, an adapter going up or down) so a new network is picked up in
// about a second instead of at the next periodic scan. One watcher runs
// per process; every Changes channel gets a signal per burst of changes.

var watch struct {
	once sync.Once
	mu   sync.Mutex
	subs []chan struct{}
}

// Changes returns a channel that receives a value soon after the system's
// network interfaces or addresses change. It may also fire for changes
// that turn out not to matter; callers re-scan. Where the system offers no
// notification, the channel never fires.
func Changes() <-chan struct{} {
	ch := make(chan struct{}, 1)
	watch.mu.Lock()
	watch.subs = append(watch.subs, ch)
	watch.mu.Unlock()
	watch.once.Do(startWatch)
	return ch
}

// notify signals every subscriber without blocking.
func notify() {
	watch.mu.Lock()
	defer watch.mu.Unlock()
	for _, ch := range watch.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
