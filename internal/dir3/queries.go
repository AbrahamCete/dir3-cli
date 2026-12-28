package dir3

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	staleAfter        = 90 * 24 * time.Hour
	servedUnitsInList = 10
	servedUnitsInGet  = 500
	maxAncestors      = 64
)

// batch collects the provenance and the caveats of the workbooks read for one response.
type batch struct {
	c        *Client
	mu       sync.Mutex
	read     map[string]Workbook
	infos    map[string]tableInfo
	repeated map[string]bool
}

func (c *Client) newBatch() *batch {
	return &batch{c: c, read: map[string]Workbook{}, infos: map[string]tableInfo{}, repeated: map[string]bool{}}
}

func scopeLabel(scope string) string { return "the " + scope + " workbook" }

// scan downloads the workbook of a scope and streams its rows. A second table of the same
// workbook can be read with extra.
func (b *batch) scan(ctx context.Context, links []link, scope string, fn func(record), extra func(*workbook) error) error {
	c := b.c
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	l, repeated, err := findLink(links, scope)
	if err != nil {
		return err
	}
	label := scopeLabel(scope)
	p, cached, err := c.fetch(ctx, l.target, label, maxWorkbookBytes, func(body []byte) error {
		if len(body) < 4 || string(body[:4]) != "PK\x03\x04" {
			return &formatError{"the file is not an XLSX workbook"}
		}
		return nil
	})
	if err != nil {
		var up *UpstreamError
		if errors.As(err, &up) && up.StatusCode == http.StatusNotFound {
			// The portal may have replaced the file: read the downloads page again next time.
			c.cache.forget(downloadsPath)
		}
		return err
	}
	info, err := scanBody(ctx, p.body, scope, fn, extra)
	if err != nil {
		if ctx.Err() == nil {
			c.cache.forget(l.target) // do not serve a damaged file again
		}
		return readError(ctx, err, label)
	}
	w := Workbook{Scope: scope, File: l.file, URL: c.baseURL + l.target, RetrievedAt: p.fetchedAt.UTC().Format(time.RFC3339), Cached: cached}
	if info.dated {
		date, stamp := info.modified.Format(time.DateOnly), info.modified.Format("2006-01-02T15:04:05")
		w.DatasetDate, w.DatasetTimestamp = &date, &stamp
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.read[scope], b.infos[scope], b.repeated[scope] = w, info, repeated
	return nil
}

func scanBody(ctx context.Context, body []byte, scope string, fn func(record), extra func(*workbook) error) (tableInfo, error) {
	wb, err := openWorkbook(ctx, body)
	if err != nil {
		return tableInfo{}, err
	}
	info, err := wb.scan(ctx, layoutOf(kindOf(scope)), fn)
	if err == nil && extra != nil {
		err = extra(wb)
	}
	return info, err
}

// each scans several scopes at once and stops at the first failure.
func (b *batch) each(ctx context.Context, links []link, scopes []string, scan func(ctx context.Context, i int, scope string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, len(scopes))
	for i, s := range scopes {
		go func() {
			err := scan(ctx, i, s)
			if err != nil {
				cancel()
			}
			errs <- err
		}()
	}
	var first error
	for range scopes {
		// The cancellation of the other scans must not hide the failure that caused it.
		if err := <-errs; err != nil && (first == nil || errors.Is(first, context.Canceled)) {
			first = err
		}
	}
	return first
}

// meta builds the shared part of a response.
func (b *batch) meta(extra ...Warning) Meta {
	m := Meta{Warnings: []Warning{}, Source: b.c.source()}
	var undated, stale, repeated, fused, invoicing []string
	bad := 0
	unknown := false
	for _, d := range scopeDefs {
		w, ok := b.read[d.name]
		if !ok {
			continue
		}
		m.Source.Workbooks = append(m.Source.Workbooks, w)
		info := b.infos[d.name]
		bad += info.bad
		if d.kind == KindInvoicing {
			invoicing = append(invoicing, d.name)
		}
		if info.fused {
			fused = append(fused, d.name)
		}
		if b.repeated[d.name] {
			repeated = append(repeated, d.name)
		}
		if w.DatasetDate == nil {
			undated, unknown = append(undated, d.name), true
			continue
		}
		if m.DatasetDate == nil || *w.DatasetDate < *m.DatasetDate {
			m.DatasetDate = w.DatasetDate
		}
		if b.c.now().Sub(info.modified) > staleAfter {
			stale = append(stale, d.name+" ("+*w.DatasetDate+")")
		}
	}
	if unknown {
		m.DatasetDate = nil // the oldest date is not known
	}
	warn := func(list []string, code, format string) {
		if len(list) > 0 {
			m.Warnings = append(m.Warnings, Warning{code, fmt.Sprintf(format, strings.Join(list, ", "))})
		}
	}
	warn(stale, "stale_dataset", "The PAE generated these workbooks more than 90 days ago: %s. Later changes in DIR3 are not included.")
	warn(undated, "dataset_date_unknown", "These workbooks do not say when they were generated: %s.")
	warn(repeated, "ambiguous_dataset", "The downloads page lists more than one workbook for: %s. The first one was used.")
	warn(fused, "fused_status_column", "This workbook publishes the responsible unit name and the status code in one cell: %s. They were separated here.")
	warn(invoicing, "invoicing_roles_not_published", "The invoicing workbooks (%s) do not say whether a unit is an Oficina Contable, Órgano Gestor, or Unidad Tramitadora. Check the exact FACe combination with the public body.")
	if bad > 0 {
		m.Warnings = append(m.Warnings, Warning{"unrecognized_rows", fmt.Sprintf("%d rows without a valid DIR3 code were skipped.", bad)})
	}
	m.Warnings = append(m.Warnings, extra...)
	return m
}

func (c *Client) source() Source {
	s := Source{
		Provider:    "Portal de Administración Electrónica (PAE)",
		Attribution: AttributionText,
		Origin:      OriginText,
		License:     LicenseURL,
		Index:       c.baseURL + downloadsPath,
		Workbooks:   []Workbook{},
	}
	if c.Loopback() {
		s.Transport = TransportLocalLoopbackOverride
	}
	return s
}

func newPage(total, offset, limit, returned int) Page {
	p := Page{TotalMatched: total, Offset: offset, Limit: limit, Returned: returned}
	if next := offset + returned; returned > 0 && next < total && next <= MaxOffset {
		p.NextOffset = &next
	}
	return p
}

func pageOf[T any](items []T, total, offset, limit int) ([]T, Page) {
	start := min(offset, len(items))
	out := append([]T{}, items[start:min(start+limit, len(items))]...)
	return out, newPage(total, offset, limit, len(out))
}

// ranked is a match with its sort key.
type ranked[T any] struct {
	rank, level, size, seq int
	item                   T
}

// best keeps the first keep matches in rank order without holding all of them.
type best[T any] struct {
	keep  int
	total int
	items []ranked[T]
}

func (b *best[T]) add(rank, level, size int, item T) {
	b.items = append(b.items, ranked[T]{rank, level, size, b.total, item})
	b.total++
	if len(b.items) >= 2*b.keep+1024 {
		b.trim()
	}
}

func (b *best[T]) trim() {
	slices.SortFunc(b.items, func(x, y ranked[T]) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank), cmp.Compare(x.level, y.level), cmp.Compare(x.size, y.size), cmp.Compare(x.seq, y.seq))
	})
	if len(b.items) > b.keep {
		clear(b.items[b.keep:])
		b.items = b.items[:b.keep]
	}
}

// mergeBest joins the matches of several scopes, keeping the scope order for ties.
func mergeBest[T any](parts []best[T], keep int) best[T] {
	out := best[T]{keep: keep}
	for _, p := range parts {
		for _, r := range p.items {
			r.seq += out.total
			out.items = append(out.items, r)
		}
		out.total += p.total
	}
	out.trim()
	return out
}

func (b *best[T]) list() []T {
	out := make([]T, len(b.items))
	for i, r := range b.items {
		out[i] = r.item
	}
	return out
}

// matchRank scores a folded name against the query words: 0 for the same text, 1 for the
// same start, 2 for whole words, and 3 for parts of words.
func matchRank(name string, words []string) (int, bool) {
	if len(words) == 0 {
		return 0, true
	}
	for _, w := range words {
		if !strings.Contains(name, w) {
			return 0, false
		}
	}
	query := strings.Join(words, " ")
	if name == query {
		return 0, true
	}
	if strings.HasPrefix(name, query+" ") {
		return 1, true
	}
	padded := " " + name + " "
	for _, w := range words {
		if !strings.Contains(padded, " "+w+" ") {
			return 3, true
		}
	}
	return 2, true
}

func levelOrLast(r record) int {
	if n := hierarchyLevel(r); n != nil {
		return *n
	}
	return 1 << 20
}

// searchUnits runs one filter over several unit workbooks.
func (c *Client) searchUnits(ctx context.Context, scopes []string, limit, offset int, match func(record, string) (int, bool)) (*UnitsResult, error) {
	links, err := c.links(ctx)
	if err != nil {
		return nil, err
	}
	b := c.newBatch()
	keep := offset + limit
	parts := make([]best[Unit], len(scopes))
	err = b.each(ctx, links, scopes, func(ctx context.Context, i int, scope string) error {
		parts[i].keep = keep
		return b.scan(ctx, links, scope, func(r record) {
			if rank, ok := match(r, scope); ok {
				u, size := unitFrom(r, scope), 0
				if rank > 0 {
					size = len(u.Name) // the shortest name is the closest to the query
				}
				parts[i].add(rank, levelOrLast(r), size, u)
			}
		}, nil)
	})
	if err != nil {
		return nil, err
	}
	all := mergeBest(parts, keep)
	res := &UnitsResult{Scopes: scopes}
	res.Units, res.Page = pageOf(all.list(), all.total, offset, limit)
	res.Meta = b.meta()
	return res, nil
}

// Search finds units by name, parent, province, or entity type.
func (c *Client) Search(ctx context.Context, q SearchQuery) (*UnitsResult, error) {
	words, err := parseQuery(q.Query)
	if err != nil {
		return nil, err
	}
	if len(words) == 0 && q.Parent == "" {
		return nil, &ValidationError{Message: "a query text or a parent code is required"}
	}
	province, err := parseTerritory("province", q.Province, provinces)
	if err != nil {
		return nil, err
	}
	if q.Type != "" && entityTypeNames[q.Type] == "" {
		return nil, &ValidationError{Message: "type must be one of: " + strings.Join(EntityTypes, ", ")}
	}
	if err := validatePage(q.Limit, q.Offset); err != nil {
		return nil, err
	}
	scopes, err := expandScopes(q.Scopes, SearchScopes, UnitScopes)
	if err != nil {
		return nil, err
	}
	if province != "" {
		// Only the local workbook has a province column.
		if len(q.Scopes) == 0 {
			scopes = []string{"eell"}
		} else if !slices.Equal(scopes, []string{"eell"}) {
			return nil, &ValidationError{Message: "province only works with scope eell: the other workbooks do not publish it"}
		}
	}
	if q.Type != "" {
		if len(q.Scopes) == 0 {
			scopes = slices.DeleteFunc(scopes, func(s string) bool { return kindOf(s) != KindUnits })
		} else if slices.ContainsFunc(scopes, func(s string) bool { return kindOf(s) != KindUnits }) {
			return nil, &ValidationError{Message: "type only works with scopes age, ccaa, eell, universidades, justicia, and instituciones"}
		}
	}
	parent := ""
	if q.Parent != "" {
		var home []string
		if parent, home, err = parseCode("parent", q.Parent); err != nil {
			return nil, err
		}
		if kindOf(home[0]) != KindUnits {
			return nil, &ValidationError{Message: "parent must be the code of an organic unit"}
		}
		if scopes = scopesUnder(home[0], scopes); len(scopes) == 0 {
			return nil, &ValidationError{Message: "none of the selected scopes contains units that depend on " + parent}
		}
	}
	withoutProvince := 0 // a province selects a single workbook, so only one scan counts
	res, err := c.searchUnits(ctx, scopes, q.Limit, q.Offset, func(r record, scope string) (int, bool) {
		codeCol, parentCol := colUnit, colParent
		if kindOf(scope) != KindUnits {
			codeCol, parentCol = colSimpleUnit, colResponsible
		}
		if parent != "" && (r.get(parentCol) != parent || r.get(codeCol) == parent) {
			return 0, false
		}
		if q.Type != "" && r.get(colEntityType) != q.Type {
			return 0, false
		}
		rank, ok := matchRank(foldSearch(r.get(codeCol+nameOf)), words)
		if !ok || province == "" {
			return rank, ok
		}
		published := cmp.Or(r.get(colProvCode), r.get(colProv))
		if published == "" {
			withoutProvince++
			return 0, false
		}
		code, known := provinces.code(published)
		return rank, known && code == province
	})
	if err != nil {
		return nil, err
	}
	if province != "" && len(q.Scopes) == 0 {
		res.Warnings = append(res.Warnings, provinceLimitedToLocal)
	}
	if withoutProvince > 0 {
		res.Warnings = append(res.Warnings, Warning{"units_without_province", fmt.Sprintf("The official workbook leaves the province of some local units blank, so a search by province cannot find them. Units left out that match the other filters: %d. To list them, repeat the search with scope eell and without province.", withoutProvince)})
	}
	return res, nil
}

var provinceLimitedToLocal = Warning{"province_limited_to_local", "The search was limited to local entities (scope eell), because only the local workbook publishes the province of each unit. Units of other administrations in this province are not included."}

// scopesUnder keeps the workbooks whose rows can depend on a unit of the home scope.
func scopesUnder(home string, scopes []string) []string {
	return slices.DeleteFunc(scopes, func(s string) bool {
		switch kindOf(s) {
		case KindUnits:
			return s != home
		case KindInvoicing:
			inv, ok := invoicingScopeFor(home)
			return !ok || s != inv
		}
		// Chambers answer to state units and to one institutional code; groups to the latter.
		return home != "instituciones" && !(s == "camaras" && home == "age")
	})
}

// NIF finds the units that publish a tax number, highest units first.
func (c *Client) NIF(ctx context.Context, q NIFQuery) (*UnitsResult, error) {
	nif, err := parseNIF(q.NIF)
	if err != nil {
		return nil, err
	}
	if err := validatePage(q.Limit, q.Offset); err != nil {
		return nil, err
	}
	scopes, err := expandScopes(q.Scopes, SearchScopes, UnitScopes)
	if err != nil {
		return nil, err
	}
	return c.searchUnits(ctx, scopes, q.Limit, q.Offset, func(r record, _ string) (int, bool) {
		return 0, strings.EqualFold(r.get(colNIF), nif)
	})
}

// Get returns the unit or office with the given code.
func (c *Client) Get(ctx context.Context, raw string) (*GetResult, error) {
	code, scopes, err := parseCode("code", raw)
	if err != nil {
		return nil, err
	}
	links, err := c.links(ctx)
	if err != nil {
		return nil, err
	}
	b := c.newBatch()
	if kindOf(scopes[0]) == KindSIR {
		return b.getOffice(ctx, links, code)
	}
	u, err := b.findUnit(ctx, links, code, scopes)
	if err != nil {
		return nil, err
	}
	return &GetResult{Unit: u, Meta: b.meta()}, nil
}

func notFound(code string) error {
	return &NotFoundError{Message: "no published DIR3 workbook contains code " + code}
}

func (b *batch) findUnit(ctx context.Context, links []link, code string, scopes []string) (*Unit, error) {
	for _, scope := range scopes {
		var found *Unit
		key := layoutOf(kindOf(scope)).key
		err := b.scan(ctx, links, scope, func(r record) {
			if found == nil && r.get(key) == code {
				u := unitFrom(r, scope)
				found = &u
			}
		}, nil)
		if err != nil {
			return nil, err
		}
		if found != nil {
			return found, nil
		}
	}
	return nil, notFound(code)
}

// getOffice joins the SIR list (territory and served units) with the list of the office's
// administration (services, type, and relations).
func (b *batch) getOffice(ctx context.Context, links []link, code string) (*GetResult, error) {
	var office *Office
	err := b.scan(ctx, links, ScopeSIR, func(r record) {
		if r.get(colSIROffice) != code {
			return
		}
		if office == nil {
			office = sirOffice(r)
		}
		addServedUnit(office, r, servedUnitsInGet)
	}, nil)
	if err != nil {
		return nil, err
	}
	warnings := []Warning{noAddress}
	lists := scopesOf(KindOffices)
	if office != nil && office.AdministrationLevel != nil {
		// Read the list of the published administration first; usually no other is needed.
		if s := officeScopeByLevel[foldText(*office.AdministrationLevel)]; s != "" {
			slices.SortStableFunc(lists, func(x, y string) int {
				return cmp.Compare(btoi(x != s), btoi(y != s))
			})
		}
	}
	for _, scope := range lists {
		var detail *Office
		var related []UnitRef
		err := b.scan(ctx, links, scope, func(r record) {
			if detail == nil && r.get(colOffice) == code {
				o := officeFrom(r, scope)
				detail = &o
			}
		}, func(wb *workbook) error {
			if detail == nil {
				return nil
			}
			_, err := wb.scan(ctx, relationLayout, func(r record) {
				if r.get(colOffice) == code {
					related = append(related, UnitRef{Code: r.get(colUnit), Name: r.text(colUnit + nameOf)})
				}
			})
			return err
		})
		if err != nil {
			return nil, err
		}
		if detail == nil {
			continue
		}
		detail.RelatedUnits = related
		if office != nil {
			detail.AutonomousCommunity, detail.Province = office.AutonomousCommunity, office.Province
			detail.ServedUnitCount, detail.ServedUnits, detail.ServedUnitsTruncated = office.ServedUnitCount, office.ServedUnits, office.ServedUnitsTruncated
		}
		if office == nil && detail.SIR != nil && *detail.SIR {
			warnings = append(warnings, Warning{"not_in_sir_list", "The list of its administration marks this office as connected to SIR, but the SIR list does not include it. Its province and served units are not published."})
		}
		if office != nil && detail.SIR != nil && !*detail.SIR {
			warnings = append(warnings, Warning{"sir_status_conflict", fmt.Sprintf("The official lists disagree about SIR. %s has B_SIR = N for this office, which is the value of sir here. %s includes the office as connected, and its province and served units come from that list. Confirm the status with the public body.", scope, ScopeSIR)})
		}
		office = detail
		break
	}
	if office == nil {
		return nil, notFound(code)
	}
	return &GetResult{Office: office, Meta: b.meta(warnings...)}, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

var noAddress = Warning{"no_address_published", "The DIR3 workbooks do not publish street addresses, telephone numbers, or opening hours of offices."}

// officeScopeByLevel maps the administration names of the SIR list to office lists.
var officeScopeByLevel = map[string]string{
	"administracion del estado":  "oficinas-age",
	"administracion autonomica":  "oficinas-ccaa",
	"administracion local":       "oficinas-eell",
	"universidades":              "oficinas-universidades",
	"administracion de justicia": "oficinas-justicia",
	"otras instituciones":        "oficinas-instituciones",
}

func sirOffice(r record) *Office {
	connected, none := true, 0
	return &Office{
		Code:                r.get(colSIROffice),
		Name:                r.get(colSIROfficeName),
		Scope:               ScopeSIR,
		AdministrationLevel: r.text(colSIRLevel),
		AutonomousCommunity: r.text(colSIRCommunity),
		Province:            r.text(colSIRProvince),
		SIR:                 &connected,
		ServedUnitCount:     &none,
	}
}

func addServedUnit(o *Office, r record, limit int) {
	*o.ServedUnitCount++
	if len(o.ServedUnits) >= limit {
		o.ServedUnitsTruncated = true
		return
	}
	o.ServedUnits = append(o.ServedUnits, UnitRef{Code: r.get(colSIRUnit), Name: r.text(colSIRUnitName)})
}

// Offices searches one office list.
func (c *Client) Offices(ctx context.Context, q OfficesQuery) (*OfficesResult, error) {
	words, err := parseQuery(q.Query)
	if err != nil {
		return nil, err
	}
	scope := cmp.Or(q.Scope, ScopeSIR)
	if !slices.Contains(OfficeScopes, scope) {
		return nil, &ValidationError{Message: "scope must be one of: " + strings.Join(OfficeScopes, ", ")}
	}
	province, err := parseTerritory("province", q.Province, provinces)
	if err != nil {
		return nil, err
	}
	community, err := parseTerritory("community", q.Community, communities)
	if err != nil {
		return nil, err
	}
	if scope != ScopeSIR && (province != "" || community != "") {
		return nil, &ValidationError{Message: "province and community only work with scope oficinas-sir: the other lists do not publish them"}
	}
	unit := ""
	if q.Unit != "" {
		var home []string
		if unit, home, err = parseCode("unit", q.Unit); err != nil {
			return nil, err
		}
		if kindOf(home[0]) != KindUnits {
			return nil, &ValidationError{Message: "unit must be the code of an organic unit"}
		}
	}
	if err := validatePage(q.Limit, q.Offset); err != nil {
		return nil, err
	}
	links, err := c.links(ctx)
	if err != nil {
		return nil, err
	}
	b := c.newBatch()
	found := best[*Office]{keep: q.Offset + q.Limit}
	if scope == ScopeSIR {
		err = b.sirOffices(ctx, links, &found, words, province, community, unit)
	} else {
		err = b.listedOffices(ctx, links, &found, scope, words, unit, q.SIROnly)
	}
	if err != nil {
		return nil, err
	}
	found.trim()
	res := &OfficesResult{Scope: scope, Offices: []Office{}}
	page, info := pageOf(found.list(), found.total, q.Offset, q.Limit)
	for _, o := range page {
		res.Offices = append(res.Offices, *o)
	}
	res.Page, res.Meta = info, b.meta(noAddress)
	return res, nil
}

// sirOffices groups the SIR rows, which repeat an office for each unit that it serves.
func (b *batch) sirOffices(ctx context.Context, links []link, found *best[*Office], words []string, province, community, unit string) error {
	type entry struct {
		office *Office
		rank   int
		serves bool
	}
	byCode := map[string]*entry{} // nil marks an office that does not match
	var order []*entry
	err := b.scan(ctx, links, ScopeSIR, func(r record) {
		code := r.get(colSIROffice)
		e, seen := byCode[code]
		if !seen {
			rank, ok := matchRank(foldSearch(r.get(colSIROfficeName)), words)
			ok = ok && inTerritory(provinces, r.get(colSIRProvince), province) && inTerritory(communities, r.get(colSIRCommunity), community)
			if ok {
				e = &entry{office: sirOffice(r), rank: rank}
				order = append(order, e)
			}
			byCode[code] = e
		}
		if e == nil {
			return
		}
		e.serves = e.serves || r.get(colSIRUnit) == unit
		addServedUnit(e.office, r, servedUnitsInList)
	}, nil)
	if err != nil {
		return err
	}
	for _, e := range order {
		if unit == "" || e.serves {
			found.add(e.rank, 0, 0, e.office)
		}
	}
	return nil
}

func inTerritory(idx territoryIndex, name, want string) bool {
	if want == "" {
		return true
	}
	code, ok := idx.code(name)
	return ok && code == want
}

func (b *batch) listedOffices(ctx context.Context, links []link, found *best[*Office], scope string, words []string, unit string, sirOnly bool) error {
	type entry struct {
		office *Office
		rank   int
	}
	var matches []entry
	related := map[string]bool{}
	err := b.scan(ctx, links, scope, func(r record) {
		rank, ok := matchRank(foldSearch(r.get(colOffice+nameOf)), words)
		if !ok || sirOnly && r.get(colSIR) != "S" {
			return
		}
		o := officeFrom(r, scope)
		matches = append(matches, entry{&o, rank})
	}, func(wb *workbook) error {
		if unit == "" {
			return nil
		}
		_, err := wb.scan(ctx, relationLayout, func(r record) {
			if r.get(colUnit) == unit {
				related[r.get(colOffice)] = true
			}
		})
		return err
	})
	if err != nil {
		return err
	}
	for _, m := range matches {
		o := m.office
		if unit == "" || related[o.Code] || o.ResponsibleCode != nil && *o.ResponsibleCode == unit {
			found.add(m.rank, 0, 0, o)
		}
	}
	return nil
}

// Datasets lists the published workbooks. Only the selected ones are downloaded, to read
// their date and row count.
func (c *Client) Datasets(ctx context.Context, q DatasetsQuery) (*DatasetsResult, error) {
	allowed := append(slices.Clone(AllScopes), ScopeGroupInvoicing)
	scopes, err := expandScopes(q.Scopes, allowed, nil)
	if err != nil {
		return nil, err
	}
	links, err := c.links(ctx)
	if err != nil {
		return nil, err
	}
	b := c.newBatch()
	err = b.each(ctx, links, scopes, func(ctx context.Context, _ int, scope string) error {
		return b.scan(ctx, links, scope, func(record) {}, nil)
	})
	if err != nil {
		return nil, err
	}
	res := &DatasetsResult{Datasets: []Dataset{}}
	for _, l := range links {
		d := Dataset{Kind: l.kind, File: l.file, ElementID: l.elementID, URL: c.baseURL + l.target}
		if l.scope != "" {
			scope := l.scope
			d.Scope = &scope
			if w, ok := b.read[scope]; ok && w.URL == d.URL {
				rows := b.infos[scope].rows
				d.DatasetDate, d.Rows = w.DatasetDate, &rows
			}
		}
		res.Datasets = append(res.Datasets, d)
	}
	if len(scopes) == 0 {
		res.Meta = b.meta(Warning{"dataset_date_requires_download", "The downloads page does not publish file dates. Select a scope to download that workbook and read its date."})
	} else {
		res.Meta = b.meta()
	}
	return res, nil
}
