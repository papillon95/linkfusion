// Package wcm handles the Windows policy that drops a second network.
//
// By default Windows 8 and later "minimize simultaneous connections": with
// a network cable plugged in, a Wi-Fi network Windows joined by itself is
// soft-disconnected (no new connections use it) and, once its traffic is
// low, disconnected and not joined again. That defeats LinkFusion's most
// common use, broadband by cable plus a phone hotspot over Wi-Fi. The
// policy (Group Policy "Minimize the number of simultaneous connections
// to the Internet or a Windows Domain", registry value fMinimizeConnections)
// set to 0 lets both stay connected. Allow sets it, saving what was there;
// Restore puts that back. Elsewhere there is no such policy.
package wcm

import "errors"

// State is the policy as LinkFusion sees it.
type State struct {
	// Applies: this system has the policy (Windows).
	Applies bool `json:"applies"`
	// Minimize: Windows drops extra networks (the default, or set so).
	Minimize bool `json:"minimize"`
	// Changed: LinkFusion set it to allow both, and can undo that.
	Changed bool `json:"changed"`
	// Relevant: there is a connected cable and a Wi-Fi adapter, so the
	// policy matters now.
	Relevant bool `json:"relevant"`
}

// ErrNotWindows is returned by Allow and Restore elsewhere.
var ErrNotWindows = errors.New("only Windows has this setting")

const stateFile = "wcm-state.json"

// saved is what the policy was before Allow.
type saved struct {
	Existed bool   `json:"existed"`
	Value   uint32 `json:"value"`
}
