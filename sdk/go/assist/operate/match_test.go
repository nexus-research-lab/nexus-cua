package operate

import (
	"testing"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

func TestMatchAcceptsShownAndFileNames(t *testing.T) {
	at := func(name, id, path string) App {
		return App{name, id, cua.ApplicationProvenance{ExecutablePath: &path}}
	}
	apps := []App{
		at("WPS Office", "com.kingsoft.wpsoffice.mac", "/Applications/wpsoffice.app/Contents/MacOS/wpsoffice"),
		at("wpscloudsvr", "com.kingsoft.cloud", "/Applications/wpsoffice.app/Contents/SharedSupport/wpscloudsvr.app/Contents/MacOS/wpscloudsvr"),
		at("Notes", "com.apple.Notes", "/System/Applications/Notes.app/Contents/MacOS/Notes"),
		{Name: "Paint", ApplicationID: "paint"},
	}
	for query, want := range map[string]int{
		"WPS Office": 0, "wps office": 0, "wpsoffice": 0, "wpsoffice.app": 0, "com.kingsoft.wpsoffice.mac": 0,
		"wpscloudsvr": 1, "Notes": 2, "paint": 3, "missing": -1, "": -1,
	} {
		if got, similar := match(apps, query); got != want {
			t.Errorf("match(%q) = %d (%v), want %d", query, got, similar, want)
		}
	}
	// A name on screen wins over another app's file name.
	apps = append(apps, at("wpsoffice", "other", "/Applications/Other.app/Contents/MacOS/Other"))
	if got, _ := match(apps, "wpsoffice"); got != 4 {
		t.Errorf("shown name lost to a file name: %d", got)
	}
}
