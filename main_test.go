package main

import (
	"testing"

	publicmanifest "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/manifest"
)

func TestEmbeddedManifestLoads(t *testing.T) {
	m, err := publicmanifest.LoadWithChecksum(manifestJSON, version)
	if err != nil {
		t.Fatalf("LoadWithChecksum: %v", err)
	}
	if m.GetPluginId() != "silo.requests.holyarrs" || m.GetPresentation().GetLicenseSpdx() != "AGPL-3.0-only" {
		t.Fatalf("plugin_id/license: %q %q", m.GetPluginId(), m.GetPresentation().GetLicenseSpdx())
	}
	if m.GetPresentation().GetPublisherName() == "Silo Community" {
		t.Fatal("the plugin is not published by Silo Community yet")
	}
	caps := m.GetCapabilities()
	if len(caps) != 1 || caps[0].GetType() != "request_router.v1" || caps[0].GetId() != "holyarrs" {
		t.Fatalf("capabilities = %v", caps)
	}
	rr := caps[0].GetRequestRouter()
	// Progress stays off until it is implemented: HolyArrs' ask steps carry
	// no byte counts, and downloads are not yet correlated with asks.
	if rr.GetReportsDownloadProgress() {
		t.Fatal("reports_download_progress must stay false")
	}
	// Whole-series asks only until season requests are verified.
	if rr.GetSupportsSeasons() {
		t.Fatal("supports_seasons must stay false")
	}
	if rr.GetApiKeyOptional() || rr.GetBaseUrlOptional() {
		t.Fatal("HolyArrs needs a base URL and an API key")
	}
	fields := map[string]bool{}
	for _, f := range caps[0].GetConfigSchema()[0].GetAdminForm().GetFields() {
		fields[f.GetKey()] = true
		for _, o := range f.GetOptions() {
			if o.GetValue() == "" {
				t.Fatalf("%s has an empty option value; Silo's route editor cannot show it", f.GetKey())
			}
		}
		switch f.GetKey() {
		case "movie_pick_rules", "show_pick_rules":
			if f.GetControl().String() != "ADMIN_FORM_CONTROL_SELECT" || !f.GetDynamicOptions() || f.GetDefaultValue().GetStringValue() != "default" {
				t.Fatalf("%s: want a dynamic select defaulting to \"default\"", f.GetKey())
			}
		case "hd_quality", "fourk_quality":
			if f.GetControl().String() != "ADMIN_FORM_CONTROL_SELECT" || !f.GetDynamicOptions() {
				t.Fatalf("%s: want a dynamic select", f.GetKey())
			}
		case "auto_approve":
			if !f.GetDefaultValue().GetBoolValue() {
				t.Fatal("auto_approve must default on")
			}
		case "supports_4k":
			if f.GetDefaultValue().GetBoolValue() {
				t.Fatal("supports_4k must default off")
			}
		}
	}
	for _, k := range []string{"supports_4k", "auto_approve", "hd_quality", "fourk_quality", "movie_pick_rules", "show_pick_rules"} {
		if !fields[k] {
			t.Fatalf("admin form is missing %s", k)
		}
	}
}
