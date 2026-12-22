package live

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// Manifest builds the proposed live scope for one application. No actions
// means read-only guidance. Supplying actions is an explicit allowlist,
// never a request for every capability the driver happened to advertise.
// The host must still obtain consent, revalidate the application and check
// the remaining authorized TTL before it calls OpenSession.
func Manifest(app cua.DiscoveryRef, ttlSeconds uint32, actions ...cua.ActionKind) (cua.CapabilityManifest, error) {
	if len(app) == 0 || len(app) > 256 || !utf8.ValidString(string(app)) ||
		strings.TrimSpace(string(app)) != string(app) || ttlSeconds == 0 {
		return cua.CapabilityManifest{}, errors.New("live: one application and a positive TTL are required")
	}
	scope := cua.CapabilityManifest{
		Mode: cua.PermissionReadOnly, ApplicationRefs: []cua.DiscoveryRef{app},
		AllowedActions: []cua.ActionKind{}, TTLSeconds: ttlSeconds,
	}
	for _, action := range actions {
		switch action {
		case cua.ActionSelectElement, cua.ActionToggleElement, cua.ActionSetExpanded, cua.ActionSetRangeValue:
		default:
			return cua.CapabilityManifest{}, ErrUnsupported
		}
		if slices.Contains(scope.AllowedActions, action) {
			return cua.CapabilityManifest{}, errors.New("live: duplicate action in proposed scope")
		}
		scope.AllowedActions = append(scope.AllowedActions, action)
		scope.Mode = cua.PermissionBounded
	}
	return scope, nil
}
