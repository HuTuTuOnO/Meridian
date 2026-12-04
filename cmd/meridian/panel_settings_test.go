package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeManagedPanelSettings(t *testing.T) {
	settings, err := normalizeManagedPanelSettings("Panel.Example.com.", "Example.com.")
	if err != nil {
		t.Fatalf("normalize managed settings: %v", err)
	}
	if settings.PanelDomain != "panel.example.com" || settings.RouteDomain != "example.com" || !settings.TLSEnabled {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	decoupled, err := normalizeManagedPanelSettings("panel.admin.example.test", "example.test")
	if err != nil || decoupled.PanelDomain != "panel.admin.example.test" || decoupled.RouteDomain != "example.test" {
		t.Fatalf("nested panel domain rejected: %+v err=%v", decoupled, err)
	}
	for _, tc := range [][2]string{
		{"example.com", "example.com"},
		{"panel.example.net", "example.com"},
		{"panel.example.com", ""},
	} {
		if _, err := normalizeManagedPanelSettings(tc[0], tc[1]); err == nil {
			t.Fatalf("normalizeManagedPanelSettings(%q, %q) unexpectedly succeeded", tc[0], tc[1])
		}
	}
}

func TestNormalizeManagedPanelDomainAcceptsWildcardForm(t *testing.T) {
	settings, err := normalizeManagedPanelDomain("panel.admin.example.test", "*.example.test")
	if err != nil {
		t.Fatalf("normalize managed panel domain: %v", err)
	}
	if settings.PanelDomain != "panel.admin.example.test" || settings.RouteDomain != "example.test" || !settings.TLSEnabled {
		t.Fatalf("unexpected settings: %+v", settings)
	}
}

func TestNormalizeManagedPanelDomainRejectsPlainRouteDomain(t *testing.T) {
	if _, err := normalizeManagedPanelDomain("panel.admin.example.test", "example.test"); err == nil {
		t.Fatal("expected wildcard marker validation error")
	}
}

func TestSaveManagedPanelSettingsRejectsRouteChangeWithManagedDNS(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.BootstrapPanelSettings("panel.old.example.com", "old.example.com", false, 9090); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`INSERT INTO sites (name, listen_port, public_host, target_url) VALUES (?, ?, ?, ?); INSERT INTO site_node_schedules (site_id, enabled, cf_record_id) VALUES (last_insert_rowid(), 1, 'record-1')`, "one", 19001, "one.old.example.com", "http://127.0.0.1:8096"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.SaveManagedPanelSettings("panel.new.example.com", "new.example.com", 9090, false); err == nil {
		t.Fatal("route-domain change with a managed DNS record was accepted")
	}
	settings, err := db.PanelSettings()
	if err != nil || settings.RouteDomain != "old.example.com" {
		t.Fatalf("route domain changed after rejection: %+v err=%v", settings, err)
	}
}

func TestNormalizeManagedPanelPrefixAcceptsWildcardForm(t *testing.T) {
	settings, err := normalizeManagedPanelPrefix("panel", "*.example.com")
	if err != nil {
		t.Fatalf("normalize panel prefix: %v", err)
	}
	if settings.PanelDomain != "panel.example.com" || settings.RouteDomain != "example.com" {
		t.Fatalf("unexpected normalized wildcard settings: %+v", settings)
	}
	if got := wildcardDomainForSettings(settings); got != "*.example.com" {
		t.Fatalf("wildcard domain = %q", got)
	}
}

func TestBootstrapPanelSettingsImportsEnvironmentOnlyOnce(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	first, err := db.BootstrapPanelSettings("panel.example.com", "example.com", false, 9090)
	if err != nil {
		t.Fatalf("bootstrap settings: %v", err)
	}
	second, err := db.BootstrapPanelSettings("other.example.net", "example.net", true, 8080)
	if err != nil {
		t.Fatalf("second bootstrap settings: %v", err)
	}
	if first != second || second.PanelDomain != "panel.example.com" || second.RouteDomain != "example.com" || second.TLSEnabled {
		t.Fatalf("environment settings were not imported once: first=%+v second=%+v", first, second)
	}
}

func TestBootstrapPanelSettingsInitializesPortWithoutDomains(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "panel-settings-port.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()

	first, err := db.BootstrapPanelSettings("", "", false, 9090)
	if err != nil {
		t.Fatalf("bootstrap empty settings: %v", err)
	}
	if first.Configured || first.PanelDomain != "" || first.RouteDomain != "" || first.TLSEnabled {
		t.Fatalf("empty bootstrap unexpectedly configured domains or TLS: %#v", first)
	}
	if first.ListenPort != 9090 {
		t.Fatalf("empty bootstrap listen_port=%d, want 9090", first.ListenPort)
	}

	persisted, err := db.PanelSettings()
	if err != nil {
		t.Fatalf("read persisted settings: %v", err)
	}
	if persisted.ListenPort != 9090 || persisted.Configured {
		t.Fatalf("persisted empty bootstrap=%#v, want port-only initialization", persisted)
	}

	second, err := db.BootstrapPanelSettings("", "", false, 8080)
	if err != nil {
		t.Fatalf("second empty bootstrap: %v", err)
	}
	if second.ListenPort != 9090 {
		t.Fatalf("second empty bootstrap overwrote listen_port=%d, want 9090", second.ListenPort)
	}
}

func TestSaveManagedPanelSettingsMigratesPrefixHosts(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if _, err := db.db.Exec(`INSERT INTO sites (name, listen_port, public_host, target_url) VALUES (?, ?, ?, ?)`, "One", 19001, "one.old.example.com", "http://127.0.0.1:8096"); err != nil {
		t.Fatalf("insert site: %v", err)
	}
	if _, err := db.BootstrapPanelSettings("panel.old.example.com", "old.example.com", false, 9090); err != nil {
		t.Fatalf("bootstrap old settings: %v", err)
	}
	settings, migrated, err := db.SaveManagedPanelSettings("panel.example.com", "example.com", 9090, false)
	if err != nil {
		t.Fatalf("save managed settings: %v", err)
	}
	if migrated != 1 || settings.PanelDomain != "panel.example.com" {
		t.Fatalf("unexpected migration result: settings=%+v migrated=%d", settings, migrated)
	}
	var host string
	if err := db.db.QueryRow("SELECT public_host FROM sites WHERE name=?", "One").Scan(&host); err != nil {
		t.Fatalf("read migrated site: %v", err)
	}
	if host != "one.example.com" {
		t.Fatalf("migrated site host = %q, want one.example.com", host)
	}
}

func TestSaveManagedPanelSettingsPreservesACMECredentials(t *testing.T) {
	db, err := openDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SavePanelACMECredentials("admin@example.com", "cloudflare", "v1:ciphertext", true); err != nil {
		t.Fatal(err)
	}
	settings, _, err := db.SaveManagedPanelSettings("panel.example.com", "example.com", 9443, true)
	if err != nil {
		t.Fatal(err)
	}
	if settings.ACMEEmail != "admin@example.com" || settings.ACMEDNSProvider != "cloudflare" || settings.ACMETokenCiphertext != "v1:ciphertext" || !settings.ACMEStaging {
		t.Fatalf("ACME credentials changed while saving panel settings: %+v", settings)
	}
}

func TestPanelTLSOverrideAcrossMigrationAndRestart(t *testing.T) {
	app := newTestApp(t)
	const host = "panel.example.com"
	const domain = "example.com"
	if _, err := app.db.BootstrapPanelSettings(host, domain, true, 9090); err != nil {
		t.Fatal(err)
	}
	if _, err := app.db.db.Exec("ALTER TABLE panel_settings DROP COLUMN tls_override; PRAGMA user_version = 65"); err != nil {
		t.Fatal(err)
	}
	if err := app.db.migrate(); err != nil {
		t.Fatal(err)
	}
	settings, err := app.db.PanelSettings()
	if err != nil || settings.TLSOverride != nil || !settings.listenerTLSEnabled() {
		t.Fatalf("migrated settings = %+v, err = %v", settings, err)
	}
	app.panelHost, app.routeDomain, app.panelListenPort, app.panelTLSEnabled = host, domain, 9090, true
	save := func(override string, want int) {
		t.Helper()
		body := strings.NewReader(`{"panel_domain":"panel.example.com","wildcard_domain":"*.example.com","listen_port":9090` + override + "}")
		response := httptest.NewRecorder()
		app.handlePanelSettings(response, httptest.NewRequest(http.MethodPost, "/api/panel-settings", body))
		if response.Code != want {
			t.Fatalf("save %q: %d %s", override, response.Code, response.Body.String())
		}
	}
	save(`,"tls_override":false`, http.StatusOK)
	save("", http.StatusOK)                             // Pre-upgrade clients omit the field.
	save(`,"tls_override":true`, http.StatusBadRequest) // No matching key pair installed.
	if _, _, err := app.db.SaveManagedPanelSettings(host, domain, 9090, true); err != nil {
		t.Fatal(err)
	}
	settings, err = app.db.BootstrapPanelSettings(host, domain, true, 9090)
	if err != nil || settings.listenerTLSEnabled() || !settings.TLSEnabled {
		t.Fatalf("settings after certificate issuance and bootstrap = %+v, err = %v", settings, err)
	}
	installReviewCertificate(t, app) // Dedicated-port listeners still need their key pair.
	app.trustedProxies, err = parseTrustedProxyCIDRs("127.0.0.1/32")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ peer, proto, want string }{
		{"127.0.0.1:9000", "https", "https://panel.example.com:8443"},
		{"192.0.2.1:9000", "https", "http://panel.example.com:9090"},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://panel.example.com:8443/api/system/restart", nil)
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		r.RemoteAddr = tc.peer
		response := httptest.NewRecorder()
		app.handleSystemRestart(response, r)
		var result struct {
			RedirectURL string `json:"redirect_url"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.RedirectURL != tc.want {
			t.Fatalf("restart from %s: %d %s", tc.peer, response.Code, response.Body.String())
		}
	}
	save(`,"tls_override":null`, http.StatusOK)
	settings, err = app.db.PanelSettings()
	if err != nil || settings.TLSOverride != nil || !settings.listenerTLSEnabled() {
		t.Fatalf("restored automatic mode = %+v, err = %v", settings, err)
	}
}
