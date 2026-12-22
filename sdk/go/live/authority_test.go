package live_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

func TestManifestNeverWidensEmptyAuthority(t *testing.T) {
	scope, err := live.Manifest("application", 30)
	if err != nil || scope.Mode != cua.PermissionReadOnly || len(scope.AllowedActions) != 0 || scope.TTLSeconds != 30 || !slices.Equal(scope.ApplicationRefs, []cua.DiscoveryRef{"application"}) {
		t.Fatal("expected a read-only grant for one application", err)
	}
	wire, err := json.Marshal(scope)
	if err != nil || !strings.Contains(string(wire), `"allowed_actions":[]`) {
		t.Fatal("empty explicit action array required")
	}
	actions := []cua.ActionKind{cua.ActionSelectElement, cua.ActionToggleElement}
	edit, err := live.Manifest("application", 10, actions...)
	if err != nil || edit.Mode != cua.PermissionBounded || !slices.Equal(edit.AllowedActions, actions) {
		t.Fatal("explicit subset lost", err)
	}
	actions[0] = cua.ActionTypeText
	if edit.AllowedActions[0] != cua.ActionSelectElement {
		t.Fatal("caller modified scope via slice alias")
	}
	for _, m := range []cua.CapabilityManifest{scope, edit} {
		if m.AllowForegroundInput || m.RestoreForegroundAfterInput || m.AllowDisplayCapture || m.AllowClipboardRead || m.AllowClipboardWrite {
			t.Fatal("unexpected secondary authority")
		}
	}
}

func TestManifestRejectsInvalidOrNonSemanticRequests(t *testing.T) {
	for _, actions := range [][]cua.ActionKind{
		{cua.ActionSetRangeValue, cua.ActionTypeText}, {cua.ActionSelectElement, cua.ActionSelectElement},
		{cua.ActionTerminateApplication}, {cua.ActionClickPoint}, {cua.ActionFocusWindow}, {"unknown"},
	} {
		scope, err := live.Manifest("app", 20, actions...)
		if err == nil || len(scope.ApplicationRefs) > 0 || len(scope.AllowedActions) > 0 {
			t.Fatal("invalid request was partially granted", actions)
		}
	}
	for _, ref := range []cua.DiscoveryRef{"", "\n", " app", "\xff", cua.DiscoveryRef(strings.Repeat("a", 257))} {
		if _, err := live.Manifest(ref, 5); err == nil {
			t.Fatal("invalid application accepted")
		}
	}
	if _, err := live.Manifest("app", 0); err == nil {
		t.Fatal("expired grant accepted")
	}
}

func TestBindRejectsIncompleteOrNilClients(t *testing.T) {
	binding := live.Binding{SessionID: "session", WindowRef: "window"}
	for _, client := range []live.Client{nil, (*cua.Client)(nil)} {
		if _, err := live.Bind(client, binding); err == nil {
			t.Fatal("nil client accepted")
		}
	}
	if _, err := live.Bind(&cua.Client{}, live.Binding{SessionID: "session"}); err == nil {
		t.Fatal("window required")
	}
	if _, err := live.Bind(&cua.Client{}, live.Binding{WindowRef: "window"}); err == nil {
		t.Fatal("session required")
	}
}
