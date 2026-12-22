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
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"idlerthing/internal/model"
	"idlerthing/internal/pricing"
)

// ---------- Generic list page machinery ----------

// statCard is one summary card above a list table.
type statCard struct {
	Label string
	Value string
}

// listColumn is one table header.
type listColumn struct {
	Key      string // sort key; "" = not sortable
	Label    string
	Sortable bool
}

// listCell is one table cell. Dot renders a status dot before Main.
type listCell struct {
	Main  string
	Sub   string
	Class string // extra td class, e.g. "mono due-warn"
	Dot   string // "ok", "off", or ""
	Badge bool   // render Main as a badge
	Link  string // wrap Main in a link
}

// listRow is one table row.
type listRow struct {
	Cells         []listCell
	Link          string // row click target
	EditURL       string
	DeleteURL     string
	DeleteConfirm string
}

// listView is the template payload for generic list pages.
type listView struct {
	listNav
	Title         string
	Sub           string
	AddLabel      string
	SearchHint    string
	Cards         []statCard
	Columns       []listColumn
	Rows          []listRow
	ActiveCount   int
	InactiveCount int
	RowCount      int
	EmptyTitle    string
	EmptySub      string
}

// section describes one generic service section (list + delete + detail).
type section struct {
	Base        string // "/shared"
	Kind        string // nav key
	Title       string
	Singular    string // one item, for flashes ("Seedbox deleted.")
	ServiceType int    // pricings/extras service_type
	AddLabel    string
	SearchHint  string
	EmptyTitle  string
	EmptySub    string
	DefaultSort string
	Columns     []listColumn
	// List returns rows for the current filter/sort.
	List func(r *http.Request, opts model.ListOptions) ([]listRow, error)
	// Counts returns active and inactive totals.
	Counts func(ctx context.Context) (int, int, error)
	// Cards returns the summary stat cards.
	Cards func(r *http.Request, active, inactive int) []statCard
	// Delete removes one entity by id.
	Delete func(ctx context.Context, id int64) error
	// Detail builds the detail view; sql.ErrNoRows → 404.
	Detail func(r *http.Request, id int64) (*detailView, error)
}

// parseListOptions reads status/q from the request; sort/dir are
// resolved by listSort (a per-user pref) at the call site.
func parseListOptions(r *http.Request) model.ListOptions {
	q := r.URL.Query()
	return model.ListOptions{
		Status: normStatus(q.Get("status")),
		Q:      strings.TrimSpace(q.Get("q")),
	}
}

// normStatus whitelists the status filter — unknown values fall back to the
// default, so a crafted ?status=bogus behaves as "active" and listnav hrefs
// can only ever carry valid states.
func normStatus(s string) string {
	switch s {
	case "inactive", "all":
		return s
	}
	return "active"
}

// handleSectionList renders a generic service list page (or htmx partial).
func (s *Server) handleSectionList(w http.ResponseWriter, r *http.Request, sec *section) {
	opts := parseListOptions(r)
	opts.Sort, opts.Dir = s.listSort(r, strings.TrimPrefix(sec.Base, "/"), sec.DefaultSort)

	rows, err := sec.List(r, opts)
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}

	// Everything the list_table partial renders is static section config
	// plus the rows — so it is filled for BOTH the full page and the htmx
	// swap. The partial ranges Columns for the header, and reads RowCount,
	// EmptyTitle/EmptySub/AddLabel for the empty state; an htmx swap that
	// omitted them rendered a header-less table and a blank empty state.
	view := listView{
		listNav:    listNav{Base: sec.Base, Status: opts.Status, Q: opts.Q, Sort: opts.Sort, Dir: opts.Dir},
		Title:      sec.Title,
		AddLabel:   sec.AddLabel,
		SearchHint: sec.SearchHint,
		Columns:    sec.Columns,
		Rows:       rows,
		RowCount:   len(rows),
		EmptyTitle: sec.EmptyTitle,
		EmptySub:   sec.EmptySub,
	}

	// htmx swaps re-render only the table partial. Skip the counts/cards
	// queries only the layout needs.
	if r.Header.Get("HX-Request") == "true" {
		data := s.newPageData(w, r, sec.Title, sec.Kind)
		data.Data = view
		s.renderNamed(w, "service_list", "list_table", data)
		return
	}

	active, inactive, err := sec.Counts(r.Context())
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	view.Sub = fmt.Sprintf("%d active · %d inactive", active, inactive)
	view.Cards = sec.Cards(r, active, inactive)
	view.ActiveCount = active
	view.InactiveCount = inactive

	data := s.newPageData(w, r, sec.Title, sec.Kind)
	data.Data = view
	s.render(w, r, "service_list", data)
}

// handleSectionDelete handles POST {base}/{id}/delete generically.
func (s *Server) handleSectionDelete(w http.ResponseWriter, r *http.Request, sec *section) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := sec.Delete(r.Context(), id); err != nil {
		// Already gone (second tab, double-click, htmx retry) is a 404 like
		// every other missing-row path, not a 500.
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	s.touchDashboard()
	s.setFlash(w, r, "ok", sec.Singular+" deleted.")
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", sec.Base)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, sec.Base, http.StatusSeeOther)
}

// handleSectionDetail renders GET {base}/{id} generically.
func (s *Server) handleSectionDetail(w http.ResponseWriter, r *http.Request, sec *section) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	view, err := sec.Detail(r, id)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	view.Extras, err = s.buildExtras(r, id, sec.ServiceType)
	if err != nil {
		http.Error(w, errMsgServerErr, http.StatusInternalServerError)
		return
	}
	data := s.newPageData(w, r, view.Title, sec.Kind)
	data.Data = view
	s.render(w, r, "service_detail", data)
}

// ---------- Generic detail page ----------

// detailBadge is a header badge on a detail page.
type detailBadge struct {
	Label string
	Class string // "", "badge-ok", "badge-off", "badge-warn"
}

// kvPair is one key/value row of an info card.
type kvPair struct {
	K     string
	V     string
	Mono  bool
	Badge bool
}

// infoCard is one card of key/value pairs.
type infoCard struct {
	Title string
	Pairs []kvPair
	Empty string // shown when Pairs is empty; hidden when ""
}

// detailView is the template payload for generic detail pages.
type detailView struct {
	Title         string
	Mono          bool // render title in mono font
	Badges        []detailBadge
	EditURL       string
	DeleteURL     string
	DeleteConfirm string
	Cards         []infoCard
	Extras        *extrasView
}

// ---------- Shared pricing/detail helpers ----------

// costKeepColumn is the SQL expression that says whether a service joined as
// svc counts as "kept". Only servers carry the flag; every other service
// type is always kept. The cost queries select it as a column rather than
// filter on it, so one pass yields both the total and how many it left out.
func costKeepColumn(serviceType int) string {
	if serviceType == model.ServiceServer {
		return "svc.keep"
	}
	return "1"
}

// unkeptCostNote is the caption under a cost card when the "leave servers
// not being kept out of the totals" setting dropped something from it.
func unkeptCostNote(excluded int) string {
	if excluded <= 0 {
		return ""
	}
	return fmt.Sprintf("excl. %d not kept", excluded)
}

// costSumUSDFor sums pricings for one service type, normalized per month in
// USD. Only ACTIVE services with active pricings count. With exchange rates
// available all currencies convert; otherwise it degrades to summing USD
// pricings only (native amounts show in the table regardless). One-time
// pricings are excluded (MonthlyUSD rejects them).
//
// With the costs_exclude_unkept setting on, servers that are not being kept
// are left out too; excluded reports how many pricings that dropped.
func (s *Server) costSumUSDFor(r *http.Request, serviceType int) (sum float64, excluded int) {
	rows, err := s.db.QueryContext(r.Context(),
		`SELECT p.currency, p.price, p.term, `+costKeepColumn(serviceType)+` FROM pricings p
		 JOIN `+model.ServiceTable[serviceType]+` svc ON svc.id = p.service_id AND svc.active = 1
		 WHERE p.service_type = ? AND p.active = 1`, serviceType)
	if err != nil {
		return 0, 0
	}
	// Drain + close the cursor BEFORE fetching rates — the exchange-rate
	// fetch must not hold the single SQLite connection hostage.
	type priceRow struct {
		currency string
		price    float64
		term     int
		keep     int
	}
	var priceRows []priceRow
	for rows.Next() {
		var pr priceRow
		if err := rows.Scan(&pr.currency, &pr.price, &pr.term, &pr.keep); err != nil {
			rows.Close()
			return 0, 0
		}
		priceRows = append(priceRows, pr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0
	}

	excludeUnkept := s.memoSettings(r).ExcludeUnkeptCosts
	rates, _ := s.rates.Get(r.Context())
	for _, pr := range priceRows {
		v, ok := pricing.MonthlyUSDRaw(&model.Pricing{Currency: pr.currency, Price: pr.price, Term: pr.term}, rates)
		if !ok {
			continue
		}
		if excludeUnkept && pr.keep == 0 {
			excluded++
			continue
		}
		sum += v
	}
	return sum, excluded
}

// costCardsFor renders both cost cards from ONE aggregation pass, plus the
// caption saying how many servers the totals leave out ("" when none).
func (s *Server) costCardsFor(r *http.Request, serviceType int) (monthly, yearly, note string) {
	sum, excluded := s.costSumUSDFor(r, serviceType)
	note = unkeptCostNote(excluded)
	if sum <= 0 {
		return "—", "—", note
	}
	return fmt.Sprintf("$%.2f/mo", sum), fmt.Sprintf("$%.2f/yr", sum*12), note
}

// costPairUSDFor is costCardsFor for the pages that show no caption (every
// service type but servers has no keep flag, so there is never one to show).
func (s *Server) costPairUSDFor(r *http.Request, serviceType int) (monthly, yearly string) {
	monthly, yearly, _ = s.costCardsFor(r, serviceType)
	return monthly, yearly
}

// pricingPairs renders a pricing as kv pairs for detail cards.
func pricingPairs(p *model.Pricing) []kvPair {
	if p == nil {
		return nil
	}
	pairs := []kvPair{
		{K: "Price", V: priceDisplay(p.Currency, p.Price, p.Term), Mono: true},
		{K: "Term", V: model.TermLabel(p.Term)},
	}
	if p.NextDueDate.Valid {
		pairs = append(pairs, kvPair{K: "Next due", V: p.NextDueDate.String, Mono: true})
	} else {
		pairs = append(pairs, kvPair{K: "Next due", V: "—"})
	}
	return pairs
}

// pricingCell builds the PRICE list cell.
func pricingCell(p *model.Pricing) listCell {
	if p == nil {
		return listCell{Main: "—", Class: "mono"}
	}
	return listCell{Main: priceDisplay(p.Currency, p.Price, p.Term), Class: "mono"}
}

// dueCell builds the DUE list cell with urgency coloring.
func dueCell(p *model.Pricing, dueSoonDays int) listCell {
	if p == nil {
		return listCell{Main: "—", Class: "mono"}
	}
	text, class := dueDisplay(p.NextDueDate, dueSoonDays)
	return listCell{Main: text, Class: ("mono " + class)}
}

// catalogName resolves a catalog entry name by table + id ("" when unset).
func (s *Server) catalogName(r *http.Request, table string, id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	var name string
	// Table names are compile-time constants.
	s.db.QueryRowContext(r.Context(), "SELECT name FROM "+table+" WHERE id = ?", id.Int64).Scan(&name)
	return name
}
