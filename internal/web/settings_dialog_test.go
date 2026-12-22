// idlerthing — a lightweight, self-hosted inventory for hosting services.
// Copyright (C) 2026 AlteredParadox
//
// This program is free software: you can redistribute it and/or modify it
// under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at your
// option) any later version.
//
// This program is distributed in the hope that it will be useful, but WITHOUT
// ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or
// FITNESS FOR A PARTICULAR PURPOSE. See the GNU Affero General Public License
// for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// hxDo issues a request the way htmx does from the settings pop-up: with
// HX-Request set and, when current is non-empty, HX-Current-URL naming the
// page the dialog is open on. A POST carries the session's CSRF token.
func hxDo(t *testing.T, client *http.Client, ts *httptest.Server, method, path, current string, vals url.Values) *http.Response {
	t.Helper()
	var req *http.Request
	var err error
	if method == http.MethodPost {
		if vals == nil {
			vals = url.Values{}
		}
		if vals.Get("csrf_token") == "" {
			vals.Set("csrf_token", sessionCSRF(t, client, ts))
		}
		req, err = http.NewRequest(method, ts.URL+path, strings.NewReader(vals.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		req, err = http.NewRequest(method, ts.URL+path, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	if current != "" {
		req.Header.Set("HX-Current-URL", current)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// validSettings is a settings form that passes validation.
func validSettings() url.Values {
	return url.Values{
		"default_currency": {"USD"}, "dashboard_currency": {"USD"},
		"due_soon_amount": {"14"}, "recently_added_amount": {"5"},
		"theme": {"dark"}, "accent_color": {"#5b9cf8"},
	}
}

// Every page but /settings itself carries the (empty) dialog and marks the
// sidebar link as its opener; /settings is the same panel as a plain page.
func TestSettingsDialogShell(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	for _, path := range []string{"/", "/servers", "/notes"} {
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body := readBody(t, resp)
		resp.Body.Close()
		for _, want := range []string{`<dialog id="settings-dialog"`, `id="settings-root"`, `href="/settings" data-settings-open`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: missing %s", path, want)
			}
		}
		// htmx history snapshots cover the shell only, and the dialog sits
		// outside it: after the shell closes, before </body>.
		if !strings.Contains(body, `<div class="shell" hx-history-elt>`) {
			t.Fatalf("%s: the shell must be the htmx history element", path)
		}
		if _, tail, _ := strings.Cut(body, "</main>"); !strings.Contains(tail, `<dialog id="settings-dialog"`) {
			t.Fatalf("%s: the dialog must come after the shell, outside the history element", path)
		}
		// ...and a history entry with no snapshot is a full page load, never
		// a list partial swapped in as the page.
		if !strings.Contains(body, `<meta name="htmx-config" content='{"refreshOnHistoryMiss":true}'>`) {
			t.Fatalf("%s: htmx must reload on a history miss", path)
		}
		// The panel is fetched on demand, not shipped with every page.
		if strings.Contains(body, "settings-panel") {
			t.Fatalf("%s: the panel must not be rendered until it is opened", path)
		}
	}

	resp, err := client.Get(ts.URL + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	for _, bad := range []string{"<dialog", "data-settings-open", "data-settings-close"} {
		if strings.Contains(body, bad) {
			t.Fatalf("standalone /settings must not contain %s", bad)
		}
	}
	for _, want := range []string{"<!doctype html>", `id="settings-root"`, "settings-panel", `<h1 class="settings-title">`} {
		if !strings.Contains(body, want) {
			t.Fatalf("standalone /settings missing %s", want)
		}
	}
}

// The dialog fragment: just the panel, with a close button, and it must
// leave a pending flash for the page load that will show it.
func TestSettingsDialogFragment(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	// Plant a flash (a non-htmx save), then open the dialog before any page
	// load consumed it.
	csrf := sessionCSRF(t, client, ts)
	vals := validSettings()
	vals.Set("csrf_token", csrf)
	postForm(t, client, ts, "/settings", vals).Body.Close()

	resp := hxDo(t, client, ts, http.MethodGet, "/settings", "", nil)
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, bad := range []string{"<html", "sidebar", "Settings saved."} {
		if strings.Contains(body, bad) {
			t.Fatalf("fragment must not contain %q", bad)
		}
	}
	for _, want := range []string{
		`class="settings-panel"`, "data-settings-close", `id="settings-title"`,
		`hx-post="/settings"`, `name="costs_exclude_unkept"`, "Change password", "API token",
		`href="/license"`, `name="csrf_token" value="` + csrf + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("fragment missing %s", want)
		}
	}

	page, err := client.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if !strings.Contains(readBody(t, page), "Settings saved.") {
		t.Fatal("opening the dialog swallowed the pending flash")
	}
}

// A save from the dialog answers with HX-Redirect back to the page it is
// open on — a same-origin path whatever HX-Current-URL claims.
func TestSettingsDialogSaveRedirectsBack(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)

	for _, c := range []struct{ current, want string }{
		{ts.URL + "/servers?status=all#notes", "/servers?status=all"},
		{"https://evil.example/yabs", "/yabs"},
		{"//evil.example", "/settings"},
		{"https://evil.example//evil.example", "/settings"},
		{"", "/settings"},
	} {
		vals := validSettings()
		vals.Set("due_soon_amount", "21")
		vals.Set("costs_exclude_unkept", "1")
		resp := hxDo(t, client, ts, http.MethodPost, "/settings", c.current, vals)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("%q: status %d, want 204", c.current, resp.StatusCode)
		}
		if got := resp.Header.Get("HX-Redirect"); got != c.want {
			t.Fatalf("%q: HX-Redirect %q, want %q", c.current, got, c.want)
		}
	}
	var due, exclude int
	database.QueryRow("SELECT due_soon_amount, costs_exclude_unkept FROM settings WHERE id = 1").Scan(&due, &exclude)
	if due != 21 || exclude != 1 {
		t.Fatalf("not saved: due=%d exclude=%d", due, exclude)
	}

	// The flash rides to the page load the redirect causes.
	page, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if !strings.Contains(readBody(t, page), "Settings saved.") {
		t.Fatal("expected the saved flash on the next page")
	}
}

// A rejected save re-renders the panel with the submission as typed: one bad
// field must not cost the other edits, and nothing is stored.
func TestSettingsDialogRejectedSaveKeepsInput(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)

	vals := validSettings()
	vals.Set("due_soon_amount", "999")
	vals.Set("recently_added_amount", "42")
	vals.Set("dashboard_currency", "EUR")
	vals.Set("theme", "light")
	vals.Set("costs_exclude_unkept", "1")
	vals.Set("accent_color", "#ZZZZZZ")
	resp := hxDo(t, client, ts, http.MethodPost, "/settings", ts.URL+"/", vals)
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
		t.Fatalf("status %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
	for _, want := range []string{
		"Nothing was saved", "Must be between 1 and 365.", "Must be a hex color",
		`name="due_soon_amount" class="pref-input mono" min="1" max="365" value="999"`,
		`name="recently_added_amount" class="pref-input mono" min="1" max="100" value="42"`,
		`<option value="EUR" selected>`,
		`name="theme" value="light" checked`,
		`name="costs_exclude_unkept" value="1" checked`,
		`value="#ZZZZZZ"`,
		"data-settings-close",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("rejected-save fragment missing %s\n%s", want, body)
		}
	}
	if strings.Contains(body, "<html") {
		t.Fatal("a rejected dialog save must answer with the fragment, not a page")
	}
	var due, exclude int
	var theme string
	database.QueryRow("SELECT due_soon_amount, costs_exclude_unkept, theme FROM settings WHERE id = 1").Scan(&due, &exclude, &theme)
	if due != 14 || exclude != 0 || theme != "dark" {
		t.Fatalf("a rejected save stored something: due=%d exclude=%d theme=%s", due, exclude, theme)
	}
}

// The standalone /settings page posts with htmx too. Its answers are the
// same fragments, minus the dialog chrome: there is no dialog to close.
func TestSettingsPageFragmentHasNoDialogChrome(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	vals := validSettings()
	vals.Set("due_soon_amount", "999")
	resp := hxDo(t, client, ts, http.MethodPost, "/settings", ts.URL+"/settings", vals)
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "Nothing was saved") || !strings.Contains(body, `<h1 class="settings-title">`) {
		t.Fatalf("expected the rejected panel with the page heading:\n%s", body)
	}
	if strings.Contains(body, "data-settings-close") || strings.Contains(body, "<html") {
		t.Fatal("a fragment for the standalone page must carry neither a close button nor a whole page")
	}

	// A good save from the page goes back to the page.
	resp = hxDo(t, client, ts, http.MethodPost, "/settings", ts.URL+"/settings", validSettings())
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("HX-Redirect") != "/settings" {
		t.Fatalf("save from the page: %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
}

// Without htmx a rejected save shows the notice on the page it renders, and
// leaves no flash behind to pop up on some later, unrelated page.
func TestSettingsRejectedSaveNoStaleFlash(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	vals := validSettings()
	vals.Set("due_soon_amount", "0")
	resp := postForm(t, client, ts, "/settings", vals)
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "Nothing was saved") || !strings.Contains(body, "<!doctype html>") {
		t.Fatal("expected the full page with the inline notice")
	}
	page, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if next := readBody(t, page); strings.Contains(next, `class="flash`) {
		t.Fatal("a rejected save left a flash for the next page")
	}
}

// Account actions from the dialog answer with their own section only, so
// the swap cannot reset unsaved edits in the rest of the panel.
func TestSettingsDialogAccountSections(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)
	tokenHash := func() sql.NullString {
		var h sql.NullString
		if err := database.QueryRow("SELECT api_token_hash FROM users WHERE email = 'admin@localhost'").Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	section := func(body, id string) {
		t.Helper()
		if !strings.HasPrefix(strings.TrimSpace(body), `<section class="settings-section" id="`+id+`">`) {
			t.Fatalf("expected only the %s section, got:\n%s", id, body)
		}
		if strings.Contains(body, "settings-panel") || strings.Contains(body, `id="settings-form"`) {
			t.Fatalf("%s: the answer must not carry the whole panel", id)
		}
	}

	// Wrong password: inline in the password section, no redirect, no flash.
	resp := hxDo(t, client, ts, http.MethodPost, "/settings/account", ts.URL+"/", url.Values{
		"action": {"password"}, "current_password": {"nope"},
		"new_password": {"newpassword1"}, "confirm_password": {"newpassword1"},
	})
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Current password is wrong.") {
		t.Fatalf("wrong password: %d\n%s", resp.StatusCode, body)
	}
	section(body, "settings-password")

	// Mismatched confirmation, same treatment.
	resp = hxDo(t, client, ts, http.MethodPost, "/settings/account", ts.URL+"/", url.Values{
		"action": {"password"}, "current_password": {testPassword},
		"new_password": {"newpassword1"}, "confirm_password": {"different12"},
	})
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "New passwords do not match.") {
		t.Fatalf("mismatch:\n%s", body)
	}
	section(body, "settings-password")

	// Token with the wrong password: refused inline, nothing minted.
	resp = hxDo(t, client, ts, http.MethodPost, "/settings/account", ts.URL+"/", url.Values{
		"action": {"token"}, "current_password": {"nope"},
	})
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "Current password is wrong.") || tokenHash().Valid {
		t.Fatalf("token with a wrong password:\n%s", body)
	}
	section(body, "settings-token")

	// Token: revealed straight in the section, with no one-time cookie left
	// to reveal it a second time on the standalone page.
	resp = hxDo(t, client, ts, http.MethodPost, "/settings/account", ts.URL+"/", url.Values{
		"action": {"token"}, "current_password": {testPassword},
	})
	body = readBody(t, resp)
	resp.Body.Close()
	section(body, "settings-token")
	if !strings.Contains(body, "will not be shown again") || !strings.Contains(body, "A token is currently set.") {
		t.Fatalf("token reveal:\n%s", body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == apiTokenCookieName {
			t.Fatal("the dialog reveal must not also plant the one-time cookie")
		}
	}
	if !tokenHash().Valid {
		t.Fatal("token hash not stored")
	}
	page, err := client.Get(ts.URL + "/settings")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readBody(t, page), "will not be shown again") {
		t.Fatal("the token was revealed a second time")
	}
	page.Body.Close()

	// A real password change: back to a full page load (the session, and
	// with it every CSRF token on the page, was replaced).
	resp = hxDo(t, client, ts, http.MethodPost, "/settings/account", ts.URL+"/servers", url.Values{
		"action": {"password"}, "current_password": {testPassword},
		"new_password": {"newpassword1"}, "confirm_password": {"newpassword1"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("HX-Redirect") != "/servers" {
		t.Fatalf("password change: %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
	page, err = client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatal(err)
	}
	defer page.Body.Close()
	if next := readBody(t, page); !strings.Contains(next, "Password changed.") {
		t.Fatal("expected the password-changed flash on the reloaded page (still signed in)")
	}
}

// "Test connection" from the dialog answers with just the result line.
func TestSettingsDialogPrometheusTest(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)

	resp := hxDo(t, client, ts, http.MethodPost, "/settings/prometheus/test", ts.URL+"/", nil)
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "No Prometheus URL configured") ||
		!strings.Contains(body, "settings-inline-err") || strings.Contains(body, "<section") {
		t.Fatalf("unconfigured: %d\n%s", resp.StatusCode, body)
	}

	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[` +
			`{"metric":{"instance":"a:9100"},"value":[1,"1"]},{"metric":{"instance":"b:9100"},"value":[1,"0"]}]}}`))
	}))
	defer promSrv.Close()
	if _, err := database.Exec("UPDATE settings SET prometheus_url = ? WHERE id = 1", promSrv.URL); err != nil {
		t.Fatal(err)
	}
	resp = hxDo(t, client, ts, http.MethodPost, "/settings/prometheus/test", ts.URL+"/", nil)
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "1 of 2 targets up") || !strings.Contains(body, "settings-inline-ok") {
		t.Fatalf("connected:\n%s", body)
	}
}

// formFlag: the panel's on/off controls send 1/0, a bare checkbox "on" or
// nothing.
func TestSettingsOnOffValues(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)
	flags := func() (public, compact, exclude int) {
		database.QueryRow("SELECT servers_public, compact_mode, costs_exclude_unkept FROM settings WHERE id = 1").
			Scan(&public, &compact, &exclude)
		return
	}

	vals := validSettings()
	vals.Set("servers_public", "1")
	vals.Set("compact_mode", "on")
	vals.Set("costs_exclude_unkept", "1")
	postForm(t, client, ts, "/settings", vals).Body.Close()
	if p, c, e := flags(); p != 1 || c != 1 || e != 1 {
		t.Fatalf("on: %d %d %d", p, c, e)
	}

	vals = validSettings()
	vals.Set("servers_public", "0")
	vals.Set("costs_exclude_unkept", "0")
	postForm(t, client, ts, "/settings", vals).Body.Close() // compact_mode absent
	if p, c, e := flags(); p != 0 || c != 0 || e != 0 {
		t.Fatalf("off: %d %d %d", p, c, e)
	}
}

// costCards reads the Monthly/Yearly stat cards (value and caption) off a
// page: "" caption when the card has none.
func costCards(t *testing.T, client *http.Client, ts *httptest.Server, path string) (monthly, yearly, note string) {
	t.Helper()
	resp, err := client.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body := readBody(t, resp)
	card := func(label string) (value, caption string) {
		_, rest, ok := strings.Cut(body, `<div class="stat-label">`+label+`</div>`)
		if !ok {
			t.Fatalf("%s: no %q card", path, label)
		}
		rest, _, _ = strings.Cut(rest, `<div class="stat-card">`)
		_, value, _ = strings.Cut(rest, `<div class="stat-value mono">`)
		value, _, _ = strings.Cut(value, "</div>")
		if _, c, ok := strings.Cut(rest, `<div class="stat-note">`); ok {
			caption, _, _ = strings.Cut(c, "</div>")
		}
		return value, caption
	}
	monthly, note = card("Monthly cost")
	var yearlyNote string
	yearly, yearlyNote = card("Yearly cost")
	if yearlyNote != note {
		t.Fatalf("%s: the two cost cards disagree on the caption: %q vs %q", path, note, yearlyNote)
	}
	return monthly, yearly, note
}

// The cost-totals option: servers with Keep off drop out of the totals on
// the dashboard and the Servers page — and only those, only when asked.
func TestCostTotalsExcludeUnkeptServers(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)

	createFullServer(t, client, ts, "kept-a", url.Values{"keep": {"on"}, "price": {"10"}})
	createFullServer(t, client, ts, "kept-b", url.Values{"keep": {"on"}, "price": {"5"}})
	createFullServer(t, client, ts, "going-a", url.Values{"price": {"7"}})
	createFullServer(t, client, ts, "going-b", url.Values{"price": {"3"}})
	// Not keeping, but inactive: already outside the totals, so it must not
	// be counted as left out either.
	createFullServer(t, client, ts, "going-inactive", url.Values{"price": {"100"}, "active": {""}})
	// Not keeping, one-time price: never part of a recurring total.
	createFullServer(t, client, ts, "going-onetime", url.Values{"price": {"500"}, "term": {"7"}})
	// Another service type has no keep flag and always counts.
	if _, err := database.Exec("INSERT INTO domains (domain, extension, active) VALUES ('example', 'com', 1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("INSERT INTO pricings (service_id, service_type, currency, price, term) VALUES (1, 4, 'USD', 2, 1)"); err != nil {
		t.Fatal(err)
	}
	var unkept int
	database.QueryRow("SELECT COUNT(*) FROM servers WHERE keep = 0").Scan(&unkept)
	if unkept != 4 {
		t.Fatalf("fixture: %d servers with keep off, want 4", unkept)
	}

	// Off (the default): everything active and recurring counts.
	if m, y, note := costCards(t, client, ts, "/servers"); m != "$25.00/mo" || y != "$300.00/yr" || note != "" {
		t.Fatalf("servers, option off: %q %q %q", m, y, note)
	}
	if m, y, note := costCards(t, client, ts, "/"); m != "$27.00/mo" || y != "$324.00/yr" || note != "" {
		t.Fatalf("dashboard, option off: %q %q %q", m, y, note)
	}

	vals := validSettings()
	vals.Set("costs_exclude_unkept", "1")
	postForm(t, client, ts, "/settings", vals).Body.Close()

	// On: the two active, recurring, not-kept servers are gone — and the
	// dashboard (cached) picked the change up at once.
	if m, y, note := costCards(t, client, ts, "/servers"); m != "$15.00/mo" || y != "$180.00/yr" || note != "excl. 2 not kept" {
		t.Fatalf("servers, option on: %q %q %q", m, y, note)
	}
	if m, y, note := costCards(t, client, ts, "/"); m != "$17.00/mo" || y != "$204.00/yr" || note != "excl. 2 not kept" {
		t.Fatalf("dashboard, option on: %q %q %q", m, y, note)
	}
	// The domain's own page is untouched.
	if m, _, note := costCards(t, client, ts, "/domains"); m != "$2.00/mo" || note != "" {
		t.Fatalf("domains: %q %q", m, note)
	}

	// Flipping a server back to Keep returns it to the totals.
	if _, err := database.Exec("UPDATE servers SET keep = 1 WHERE hostname = 'going-a'"); err != nil {
		t.Fatal(err)
	}
	if m, _, note := costCards(t, client, ts, "/servers"); m != "$22.00/mo" || note != "excl. 1 not kept" {
		t.Fatalf("servers after keeping going-a: %q %q", m, note)
	}

	// With every priced server left out the cards read as empty, not $0.
	if _, err := database.Exec("UPDATE servers SET keep = 0"); err != nil {
		t.Fatal(err)
	}
	if m, y, note := costCards(t, client, ts, "/servers"); m != "—" || y != "—" || note != "excl. 4 not kept" {
		t.Fatalf("servers, all left out: %q %q %q", m, y, note)
	}
}
