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
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"idlerthing/internal/prom"
)

// Settings live in a pop-up: the sidebar link fetches GET /settings with htmx
// and app.js shows the fragment in a modal <dialog> over whatever page is
// open. Each form in it posts with htmx and swaps only its own part of the
// panel, so a wrong password does not wipe unsaved edits elsewhere.
//
// Every handler here therefore answers two ways:
//
//   - an htmx request gets a fragment (the panel, or one section of it) with
//     any error inline, or — once something that restyles the page or rotates
//     the session has been saved — an HX-Redirect back to the page the dialog
//     is open on, where the flash reports it;
//   - anything else (no script, a bookmarked /settings) gets the same panel
//     as an ordinary page, with the classic flash + redirect round trip.

// settingsNotice is an inline status line inside the settings panel.
type settingsNotice struct {
	Kind    string // "ok" or "err"
	Message string
}

// settingsView is the template payload for the settings panel.
type settingsView struct {
	DefaultCurrency    string
	DashboardCurrency  string
	DueSoon            string // strings: an invalid submission is shown back as typed
	RecentlyAdded      string
	Theme              string
	ServersPublic      bool
	AccentColor        string
	Compact            bool
	ExcludeUnkeptCosts bool
	PrometheusEnabled  bool
	PrometheusURL      string
	Currencies         []string
	TokenSet           bool
	RevealedToken      string // shown once after generation
	Version            string // build version, shown in the About section
	Errors             map[string]string
	// Dialog is true for the pop-up, false for the standalone /settings
	// page (which needs no close button).
	Dialog bool
	// One notice per independently swapped part of the panel.
	Notice         *settingsNotice // the main form
	PasswordNotice *settingsNotice
	TokenNotice    *settingsNotice
	PromNotice     *settingsNotice // "Test connection" result
}

// Template names of the panel and of the parts a form can swap on its own.
const (
	tmplSettingsPanel    = "settings_panel"
	tmplSettingsPassword = "settings_password"
	tmplSettingsToken    = "settings_token"
	tmplSettingsProm     = "settings_prom_result"
)

// isHTMX reports whether the request was issued by htmx.
func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// savedSettingsView is the panel payload for the settings as stored.
func (s *Server) savedSettingsView(r *http.Request) settingsView {
	row := s.memoSettings(r)
	view := settingsView{
		DefaultCurrency:    row.DefaultCurrency,
		DashboardCurrency:  row.DashboardCurrency,
		DueSoon:            strconv.Itoa(row.DueSoon),
		RecentlyAdded:      strconv.Itoa(row.RecentlyAdded),
		Theme:              row.Theme,
		ServersPublic:      row.ServersPublic,
		AccentColor:        row.AccentColor,
		Compact:            row.Compact,
		ExcludeUnkeptCosts: row.ExcludeUnkeptCosts,
		PrometheusEnabled:  row.PrometheusEnabled,
		PrometheusURL:      row.PrometheusURL,
	}
	s.fillSettingsChrome(r, &view)
	return view
}

// fillSettingsChrome fills the parts of the view that are not form input:
// the currency list, the build version and whether an API token exists.
func (s *Server) fillSettingsChrome(r *http.Request, view *settingsView) {
	view.Currencies = currencies
	view.Version = s.Version()
	if u := userFromCtx(r.Context()); u != nil {
		var tokenHash *string
		s.db.QueryRowContext(r.Context(),
			"SELECT api_token_hash FROM users WHERE id = ?", u.ID).Scan(&tokenHash)
		view.TokenSet = tokenHash != nil && *tokenHash != ""
	}
}

// handleSettingsGet renders GET /settings: the dialog fragment for htmx, the
// standalone page otherwise.
func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	view := s.savedSettingsView(r)
	view.RevealedToken = s.popRevealedToken(w, r)
	s.renderSettings(w, r, view)
}

// fromSettingsPage reports whether an htmx request was issued from the
// standalone /settings page rather than from the dialog on some other page.
// The page's forms post with htmx too (same markup), and there is no dialog
// on it (layout.html), so HX-Current-URL tells the two apart.
func fromSettingsPage(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("HX-Current-URL"))
	return err == nil && u.Path == routeSettings
}

// renderSettings renders the whole panel — as a fragment for htmx (dialog
// chrome included unless the request came from the standalone page), as the
// standalone page otherwise.
func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, view settingsView) {
	if isHTMX(r) {
		view.Dialog = !fromSettingsPage(r)
		s.renderSettingsPart(w, r, tmplSettingsPanel, view)
		return
	}
	data := s.newPageData(w, r, "Settings", "settings")
	data.Data = view
	s.render(w, r, "settings", data)
}

// renderSettingsPart renders one named part of the panel for an htmx swap.
// It deliberately does not go through newPageData: that pops the flash
// cookie, and a fragment has no banner to show it in — the flash must
// survive for the page load that follows.
func (s *Server) renderSettingsPart(w http.ResponseWriter, r *http.Request, name string, view settingsView) {
	data := pageData{Data: view}
	if sess := sessionFromCtx(r.Context()); sess != nil {
		data.CSRFToken = sess.CSRFToken
	}
	s.renderNamed(w, "settings", name, data)
}

// settingsDone ends a successful settings POST whose effect reaches beyond
// the panel (theme, accent, totals, a rotated session): flash, then send the
// browser back to a full page load. For htmx that is the page the dialog is
// open on (HX-Current-URL, validated down to a same-origin path); a 303
// would be followed by htmx itself and swapped into the form.
func (s *Server) settingsDone(w http.ResponseWriter, r *http.Request, message string) {
	s.setFlash(w, r, "ok", message)
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", safeRedirectTarget(r.Header.Get("HX-Current-URL"), routeSettings))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, routeSettings, http.StatusSeeOther)
}

// settingsFail reports a failed account/prometheus action: inline in the
// part of the panel that submitted it for htmx, as a flash on /settings
// otherwise. part names the template to re-render.
func (s *Server) settingsFail(w http.ResponseWriter, r *http.Request, part, message string) {
	if !isHTMX(r) {
		s.setFlash(w, r, "err", message)
		http.Redirect(w, r, routeSettings, http.StatusSeeOther)
		return
	}
	s.renderSettingsNotice(w, r, part, &settingsNotice{Kind: "err", Message: message})
}

// renderSettingsNotice re-renders one part of the panel carrying a notice.
func (s *Server) renderSettingsNotice(w http.ResponseWriter, r *http.Request, part string, notice *settingsNotice) {
	var view settingsView
	s.fillSettingsChrome(r, &view)
	switch part {
	case tmplSettingsPassword:
		view.PasswordNotice = notice
	case tmplSettingsToken:
		view.TokenNotice = notice
	case tmplSettingsProm:
		view.PromNotice = notice
	}
	s.renderSettingsPart(w, r, part, view)
}

// formFlag reads an on/off form field. The panel's segmented controls send
// "1"/"0"; a bare checkbox (what the settings page used to post) sends "on"
// or nothing at all.
func formFlag(r *http.Request, name string) bool {
	v := r.FormValue(name)
	return v != "" && v != "0"
}

// handleSettingsUpdate handles POST /settings (everything but the account).
func (s *Server) handleSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	errs := map[string]string{}

	defaultCur := validCurrency(r.FormValue("default_currency"))
	dashCur := validCurrency(r.FormValue("dashboard_currency"))
	theme := r.FormValue("theme")
	if theme != "dark" && theme != "light" {
		theme = "dark"
	}
	dueSoon, err := strconv.Atoi(r.FormValue("due_soon_amount"))
	if err != nil || dueSoon < 1 || dueSoon > 365 {
		errs["due_soon_amount"] = "Must be between 1 and 365."
	}
	recent, err := strconv.Atoi(r.FormValue("recently_added_amount"))
	if err != nil || recent < 1 || recent > 100 {
		errs["recently_added_amount"] = "Must be between 1 and 100."
	}
	serversPublic := formFlag(r, "servers_public")
	compact := formFlag(r, "compact_mode")
	excludeUnkept := formFlag(r, "costs_exclude_unkept")
	promEnabled := formFlag(r, "prometheus_enabled")
	promURL := strings.TrimSpace(r.FormValue("prometheus_url"))
	if promEnabled && !validPromURL(promURL) {
		errs["prometheus_url"] = "Must be an http(s) URL, e.g. http://localhost:9090."
	}

	accentInput := strings.TrimSpace(r.FormValue("accent_color"))
	accent := strings.ToLower(accentInput)
	if accent == "" {
		// Field absent (older clients) — keep the current (memoized) value.
		accent = s.memoSettings(r).AccentColor
		if !accentColorRe.MatchString(accent) {
			accent = defaultAccent
		}
		accentInput = accent
	} else if !accentColorRe.MatchString(accent) {
		errs["accent_color"] = "Must be a hex color like #5b9cf8."
	}

	if len(errs) > 0 {
		// Show the submission back as typed, so one bad field does not
		// cost the rest of the edits.
		view := settingsView{
			DefaultCurrency:    defaultCur,
			DashboardCurrency:  dashCur,
			DueSoon:            r.FormValue("due_soon_amount"),
			RecentlyAdded:      r.FormValue("recently_added_amount"),
			Theme:              theme,
			ServersPublic:      serversPublic,
			AccentColor:        accentInput,
			Compact:            compact,
			ExcludeUnkeptCosts: excludeUnkept,
			PrometheusEnabled:  promEnabled,
			PrometheusURL:      promURL,
			Errors:             errs,
			Notice:             &settingsNotice{Kind: "err", Message: "Nothing was saved — fix the marked fields and save again."},
		}
		s.fillSettingsChrome(r, &view)
		s.renderSettings(w, r, view)
		return
	}

	if _, err := s.db.ExecContext(r.Context(), `
		UPDATE settings SET default_currency = ?, dashboard_currency = ?,
			due_soon_amount = ?, recently_added_amount = ?, theme = ?,
			servers_public = ?, accent_color = ?, compact_mode = ?,
			prometheus_enabled = ?, prometheus_url = ?,
			costs_exclude_unkept = ?,
			updated_at = CURRENT_TIMESTAMP
		WHERE id = 1`,
		defaultCur, dashCur, dueSoon, recent, theme, boolToIntWeb(serversPublic),
		accent, boolToIntWeb(compact), boolToIntWeb(promEnabled), promURL,
		boolToIntWeb(excludeUnkept)); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	s.touchDashboard()
	s.settingsDone(w, r, "Settings saved.")
}

// handleSettingsAccount handles POST /settings/account (action=password|token).
func (s *Server) handleSettingsAccount(w http.ResponseWriter, r *http.Request) {
	u := userFromCtx(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	switch r.FormValue("action") {
	case "password":
		s.changePassword(w, r, u)
	case "token":
		s.generateAPIToken(w, r, u)
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
	}
}

// verifyCurrentPassword re-authenticates the session's user with the
// submitted current_password before a durable credential change. On failure
// it has already written the response (the error shown in part, see
// settingsFail), and returns false.
//
// Same per-source budget as /login: a stolen session cookie must not buy
// unthrottled online guessing of the real password (which is what survives
// a session wipe and may be reused elsewhere). Checked before the bcrypt
// verify, so refused attempts are cheap.
func (s *Server) verifyCurrentPassword(w http.ResponseWriter, r *http.Request, u *user, part string) bool {
	ip := s.clientIP(r)
	if !s.allowSource(ip) {
		s.settingsFail(w, r, part, "Too many attempts. Try again later.")
		return false
	}

	var hash string
	if err := s.db.QueryRowContext(r.Context(),
		"SELECT password_hash FROM users WHERE id = ?", u.ID).Scan(&hash); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return false
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(r.FormValue("current_password"))) != nil {
		// Same proxy-aware source as the login failures, so one fail2ban
		// filter catches an attacker who got as far as a session too.
		slog.Warn("login: failed password-change verification", "from", ip)
		s.settingsFail(w, r, part, "Current password is wrong.")
		return false
	}
	return true
}

// changePassword validates + updates the password, killing other sessions.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u *user) {
	newPass := r.FormValue("new_password")
	confirm := r.FormValue("confirm_password")

	if !s.verifyCurrentPassword(w, r, u, tmplSettingsPassword) {
		return
	}
	if len(newPass) < 8 || len(newPass) > 72 {
		// bcrypt reads at most 72 bytes — reject longer instead of 500ing.
		s.settingsFail(w, r, tmplSettingsPassword, "New password must be 8–72 characters.")
		return
	}
	if newPass != confirm {
		s.settingsFail(w, r, tmplSettingsPassword, "New passwords do not match.")
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(newPass), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(r.Context(),
		`UPDATE users SET password_hash = ?, api_token_hash = NULL,
			updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		string(newHash), u.ID); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	// Invalidate ALL sessions for the user — including the current one,
	// since a stolen copy of that cookie would otherwise stay valid. A
	// fresh session is issued on the response right after.
	if _, err := tx.ExecContext(r.Context(),
		"DELETE FROM sessions WHERE user_id = ?", u.ID); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	if err := s.createSession(w, r, u.ID); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	// A full page load, not a fragment: the session was just replaced, so
	// every CSRF token on the page under the dialog is dead.
	s.settingsDone(w, r, "Password changed. All sessions were rotated and the API token was revoked.")
}

// apiTokenCookieName carries the freshly generated API token across the
// PRG redirect — the plaintext is shown exactly once.
const apiTokenCookieName = "idler_api_token"

// generateAPIToken creates a new API token and stores its sha256. A plain
// form post redirects (PRG) with the plaintext riding a one-time cookie —
// rendering it directly with a 200 would regenerate+revoke the token on
// every F5. An htmx post is not in the browser's history, so there the
// token is rendered straight into the dialog's token section.
func (s *Server) generateAPIToken(w http.ResponseWriter, r *http.Request, u *user) {
	// A token outlives every session and skips CSRF, so minting one is a
	// credential change: a stolen session alone must not be enough.
	if !s.verifyCurrentPassword(w, r, u, tmplSettingsToken) {
		return
	}
	token, err := randomToken(32)
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256([]byte(token))
	if _, err := s.db.ExecContext(r.Context(),
		"UPDATE users SET api_token_hash = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		hex.EncodeToString(sum[:]), u.ID); err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	if isHTMX(r) {
		view := settingsView{RevealedToken: token}
		s.fillSettingsChrome(r, &view)
		s.renderSettingsPart(w, r, tmplSettingsToken, view)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     apiTokenCookieName,
		Value:    token,
		Path:     routeSettings,
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, routeSettings, http.StatusSeeOther)
}

// popRevealedToken reads and clears the one-time API-token cookie.
func (s *Server) popRevealedToken(w http.ResponseWriter, r *http.Request) string {
	cookie, err := r.Cookie(apiTokenCookieName)
	if err != nil || cookie.Value == "" {
		return ""
	}
	http.SetCookie(w, &http.Cookie{
		Name: apiTokenCookieName, Value: "", Path: routeSettings, HttpOnly: true, MaxAge: -1,
	})
	return cookie.Value
}

// validCurrency returns the code when supported, else USD.
func validCurrency(code string) string {
	for _, c := range currencies {
		if code == c {
			return code
		}
	}
	return "USD"
}

func boolToIntWeb(b bool) int {
	if b {
		return 1
	}
	return 0
}

// handlePrometheusTest handles POST /settings/prometheus/test — runs an `up`
// instant query against the configured URL and reports the outcome (next to
// the button for htmx, as a flash otherwise).
func (s *Server) handlePrometheusTest(w http.ResponseWriter, r *http.Request) {
	// The SAVED url, whether or not the feature is enabled: the point of
	// the button is to validate the endpoint before switching it on.
	baseURL := strings.TrimRight(strings.TrimSpace(s.memoSettings(r).PrometheusURL), "/")
	if baseURL == "" || !validPromURL(baseURL) {
		s.settingsFail(w, r, tmplSettingsProm, "No Prometheus URL configured — save settings first.")
		return
	}
	samples, err := prom.New(baseURL).Query(r.Context(), "up")
	if err != nil {
		s.settingsFail(w, r, tmplSettingsProm, "Connection failed: "+err.Error())
		return
	}
	up := 0
	for _, sample := range samples {
		if sample.Value == 1 {
			up++
		}
	}
	message := "Connected — " + strconv.Itoa(up) + " of " + strconv.Itoa(len(samples)) + " targets up."
	if isHTMX(r) {
		s.renderSettingsNotice(w, r, tmplSettingsProm, &settingsNotice{Kind: "ok", Message: message})
		return
	}
	s.setFlash(w, r, "ok", message)
	http.Redirect(w, r, routeSettings, http.StatusSeeOther)
}
