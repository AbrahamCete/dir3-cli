package dir3

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

func unitCodes(units []Unit) string {
	var out []string
	for _, u := range units {
		out = append(out, u.Code)
	}
	return strings.Join(out, " ")
}

func officeCodes(offices []Office) string {
	var out []string
	for _, o := range offices {
		out = append(out, o.Code)
	}
	return strings.Join(out, " ")
}

func nodeCodes(nodes []TreeNode) string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Code)
	}
	return strings.Join(out, " ")
}

func TestSearch(t *testing.T) {
	tests := []struct {
		name     string
		q        SearchQuery
		want     string
		requests int32
	}{
		{"closest name first", SearchQuery{Query: "AYUNTAMIENTO madrid", Scopes: []string{"eell"}}, "L01280796 L01280730", 2},
		{"accents and tabs", SearchQuery{Query: "intervencion general", Scopes: []string{"eell"}}, "LA0000812", 2},
		{"all unit workbooks", SearchQuery{Query: "alicante"}, "U00100001 EA0001296", 9},
		{"two scopes", SearchQuery{Query: "grupos", Scopes: []string{"gal", "instituciones", "gal"}}, "I99999996", 3},
		{"children", SearchQuery{Parent: "ea0008567", Scopes: []string{"age"}}, "EA0054947 EA0001296", 2},
		{"children in default scopes", SearchQuery{Parent: "EA0008567"}, "EA0054947 EA0001296 CC0000002", 3},
		{"root is not its own child", SearchQuery{Parent: "A99999999", Scopes: []string{"ccaa"}}, "A01002820", 2},
		{"invoicing units of a body", SearchQuery{Parent: "L01280730", Scopes: []string{"ugep"}}, "GE0000105", 2},
		{"invoicing by name", SearchQuery{Query: "o.g. patrimonio", Scopes: []string{"ugep"}}, "GE0012610", 6},
		{"province narrows to local units", SearchQuery{Query: "ayuntamiento", Province: "La Coruña"}, "L01150309", 2},
		{"type skips other tables", SearchQuery{Query: "alicante", Type: "UN"}, "U00100001", 7},
		{"no match", SearchQuery{Query: "zzzz", Scopes: []string{"age"}}, "", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			tt.q.Limit = 10
			res, err := c.Search(context.Background(), tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if got := unitCodes(res.Units); got != tt.want || srv.Hits.Load() != tt.requests {
				t.Fatalf("units = %q, want %q; %d requests, want %d", got, tt.want, srv.Hits.Load(), tt.requests)
			}
			if res.Units == nil || text(res.DatasetDate) != "2026-06-29" || res.Source.Attribution != AttributionText {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

// localRow builds a row of the local workbook that hangs from the local root.
func localRow(code, name, entityType, provinceCode, province, date string) []string {
	return []string{code, name, "3", entityType, "1", provinceCode, province, "LA9999999", "Entidades Locales", code, name, "N", "", "", "V", date}
}

func TestSearchProvinceWarnings(t *testing.T) {
	const omitted, limited = "units_without_province", "province_limited_to_local"
	eell := []string{"eell"}
	tests := []struct {
		name    string
		q       SearchQuery
		want    string
		omitted int // units that the warning must count; 0 means no warning
		limited bool
	}{
		{"every match is omitted", SearchQuery{Query: "comarca", Province: "Zaragoza", Scopes: eell}, "", 2, false},
		{"default scope", SearchQuery{Query: "comarca", Province: "Zaragoza"}, "", 2, true},
		{"some matches are omitted", SearchQuery{Query: "aranda", Province: "Zaragoza", Scopes: eell}, "L01500001", 1, false},
		{"only the selected type counts", SearchQuery{Parent: "LA9999999", Type: "CO", Province: "50", Scopes: eell}, "", 2, false},
		{"only children of the parent count", SearchQuery{Parent: "L06500001", Province: "50", Scopes: eell}, "", 0, false},
		{"the root is not its own child", SearchQuery{Parent: "LA9999999", Province: "50", Scopes: eell}, "L01500001", 3, false},
		{"later page", SearchQuery{Query: "aranda", Province: "Zaragoza", Scopes: eell, Offset: 5}, "", 1, false},
		{"other provinces are not omitted units", SearchQuery{Query: "ayuntamiento", Province: "Teruel", Scopes: eell}, "", 0, false},
		{"default scope without omitted units", SearchQuery{Query: "ayuntamiento", Province: "Zaragoza"}, "L01500001", 0, true},
		{"no province", SearchQuery{Query: "comarca", Scopes: eell}, "L06500001 L06500002", 0, false},
		{"no province or scope", SearchQuery{Query: "comarca"}, "L06500001 L06500002", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			srv.File("Listado Unidades EELL.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.LocalHeader,
				localRow("L06500001", "Comarca del Aranda", "CO", "", "", ""),
				localRow("L06500002", "Comarca de Valdejalón", "CO", "", "", ""),
				localRow("L07500003", "Consorcio Valdejalón", "CS", "", "", ""),
				localRow("L01500001", "Ayuntamiento de Aranda de Moncayo", "AY", "50", "Zaragoza", ""),
				[]string{"LA9999999", "Entidades Locales", "3", "", "0", "", "", "LA9999999", "Entidades Locales", "LA9999999", "Entidades Locales", "N", "", "", "V"},
			))
			tt.q.Limit = 10
			res, err := c.Search(context.Background(), tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if got := unitCodes(res.Units); got != tt.want {
				t.Errorf("units = %q, want %q", got, tt.want)
			}
			messages := map[string]string{}
			for _, w := range res.Warnings {
				messages[w.Code] = w.Message
			}
			if m, ok := messages[omitted]; ok != (tt.omitted > 0) || ok && !strings.Contains(m, fmt.Sprintf(": %d.", tt.omitted)) {
				t.Errorf("%s = %q, want %d units", omitted, m, tt.omitted)
			}
			if m, ok := messages[limited]; ok != tt.limited || ok && !strings.Contains(m, "eell") {
				t.Errorf("%s = %q, want present: %v", limited, m, tt.limited)
			}
		})
	}
}

func TestPlaceholderDatesAreNull(t *testing.T) {
	for published, want := range map[string]string{"99/99/99": "<nil>", "99/99/9999": "<nil>", "09/09/99": "09/09/99", "27/11/23": "27/11/23"} {
		c, srv := newTestClient(t)
		srv.File("Listado Unidades EELL.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.LocalHeader,
			localRow("L01500001", "Ayuntamiento de Aranda de Moncayo", "AY", "50", "Zaragoza", published)))
		srv.File("Listado Camaras de Comercio.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.SimpleHeader,
			[]string{"CC0000002", "Cámara de Comercio de España", "1", "EA0008567", "Presidencia del Gobierno", "V", published}))
		srv.File("Listado Oficinas EELL.xlsx").Body = dir3test.XLSX(
			dir3test.Data(dir3test.OfficeHeader, []string{"O00000672", "Registro General", "3", "1", "L01280796", "Ayuntamiento de Madrid", "", "", "S", "S", "N", "N", "S", "V", published}),
			dir3test.Data(dir3test.RelationHeader, []string{"O00000672", "Registro General", "LA0000812", "Intervención General"}))
		for _, code := range []string{"L01500001", "CC0000002", "O00000672"} {
			res, err := c.Get(context.Background(), code)
			if err != nil {
				t.Fatal(err)
			}
			var date *string
			if res.Unit != nil {
				date = res.Unit.CreationDateRaw
			} else {
				date = res.Office.CreationDateRaw
			}
			if got := text(date); got != want {
				t.Errorf("%s: %q became %q, want %q", code, published, got, want)
			}
		}
	}
}

func TestSearchPages(t *testing.T) {
	c, _ := newTestClient(t)
	var got []string
	for offset := 0; ; {
		res, err := c.Search(context.Background(), SearchQuery{Query: "ayuntamiento", Scopes: []string{"eell"}, Limit: 2, Offset: offset})
		if err != nil || res.TotalMatched != 3 {
			t.Fatalf("%+v, %v", res, err)
		}
		got = append(got, unitCodes(res.Units))
		if res.NextOffset == nil {
			break
		}
		offset = *res.NextOffset
	}
	if want := []string{"L01280796 L01150309", "L01280730"}; !slices.Equal(got, want) {
		t.Fatalf("pages = %q", got)
	}
}

func TestBestKeepsTheFirstMatches(t *testing.T) {
	b := best[int]{keep: 3}
	for i := range 5000 {
		b.add(5000-i, 0, 0, i)
	}
	b.trim()
	if got := b.list(); b.total != 5000 || !slices.Equal(got, []int{4999, 4998, 4997}) {
		t.Fatalf("total %d, items %v", b.total, got)
	}
}

func TestNIF(t *testing.T) {
	c, _ := newTestClient(t)
	for in, want := range map[string]string{"P2807900B": "L01280796 LA0000812", "p-2807900.b": "L01280796 LA0000812", "G14505846": "GA0000001", "A00000000": ""} {
		res, err := c.NIF(context.Background(), NIFQuery{NIF: in, Limit: 10})
		if err != nil || unitCodes(res.Units) != want {
			t.Errorf("%s = %v, %v", in, res, err)
		}
	}
}

func TestNIFAcceptsEveryPublishedControlCharacter(t *testing.T) {
	// The local workbook publishes P3148400W, whose last letter is not a standard one.
	c, srv := newTestClient(t)
	row := []string{"L01314846", "Ayuntamiento de Prueba", "3", "AY", "1", "31", "Navarra", "LA9999999", "Entidades Locales", "L01314846", "", "N", "", "", "V", "", "P3148400W"}
	srv.File("Listado Unidades EELL.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.LocalHeader, row))
	for _, in := range []string{"P3148400W", "p-3148400-w"} {
		res, err := c.NIF(context.Background(), NIFQuery{NIF: in, Scopes: []string{"eell"}, Limit: 1})
		if err != nil || unitCodes(res.Units) != "L01314846" {
			t.Errorf("%s = %+v, %v", in, res, err)
		}
	}
}

func TestGetUnitReadsEveryRepeatedColumn(t *testing.T) {
	c, srv := newTestClient(t)
	res, err := c.Get(context.Background(), " ea0001296 ")
	if err != nil || srv.Hits.Load() != 2 {
		t.Fatalf("%v after %d requests", err, srv.Hits.Load())
	}
	u := res.Unit
	if u.Name != "Autoridad Portuaria de Alicante" || text(u.ParentName) != "Presidencia del Gobierno" || text(u.RootCode) != "EA0008567" ||
		text(u.PublicEntityCode) != "EA0001296" || text(u.PublicEntityName) != u.Name || !*u.InPublicEntity || *u.HierarchyLevel != 2 ||
		text(u.Status) != "Vigente" || text(u.EntityType) != "Autoridades Portuarias y Puertos del Estado" || u.CreationDateRaw != nil {
		t.Errorf("unit = %+v", u)
	}
	res, err = c.Get(context.Background(), "L01280796")
	if err != nil || text(res.Unit.Contacts) != "ccinstitucional@munimadrid.es" || text(res.Unit.Province) != "Madrid" || res.Unit.PublicEntityName != nil {
		t.Errorf("local unit = %+v, %v", res, err)
	}
}

func TestGetInvoicingUnitWithFusedColumn(t *testing.T) {
	c, _ := newTestClient(t)
	res, err := c.Get(context.Background(), "GE0013742")
	if err != nil {
		t.Fatal(err)
	}
	u, w := res.Unit, codes(res.Warnings)
	if text(u.ResponsibleName) != "Autoridad Portuaria de Alicante" || text(u.StatusCode) != "V" || text(u.CreationDateRaw) != "27/07/17" || text(u.NIF) != "Q0367005F" {
		t.Errorf("unit = %+v", u)
	}
	if !w["fused_status_column"] || !w["invoicing_roles_not_published"] {
		t.Errorf("warnings = %v", w)
	}
}

func TestGetOffice(t *testing.T) {
	c, srv := newTestClient(t)
	res, err := c.Get(context.Background(), "O00000672")
	if err != nil {
		t.Fatal(err)
	}
	o := res.Office
	if srv.Hits.Load() != 3 || text(o.Province) != "Madrid" || *o.ServedUnitCount != 2 || !*o.Information || text(o.ResponsibleCode) != "L01280796" ||
		len(o.RelatedUnits) != 1 || o.RelatedUnits[0].Code != "LA0000812" || !codes(res.Warnings)["no_address_published"] {
		t.Errorf("office = %+v after %d requests, warnings %v", o, srv.Hits.Load(), res.Warnings)
	}
	res, err = c.Get(context.Background(), "O00000999")
	if err != nil || text(res.Office.OfficeType) != "Auxiliar" || text(res.Office.ParentOfficeName) != "Registro General del Ayuntamiento de Madrid" || *res.Office.SIR || res.Office.ServedUnitCount != nil {
		t.Errorf("office outside SIR = %+v, %v", res, err)
	}
	if res, err = c.Get(context.Background(), "O00000318"); err != nil || !codes(res.Warnings)["not_in_sir_list"] {
		t.Errorf("office missing from the SIR list = %+v, %v", res, err)
	}
	if res, err = c.Get(context.Background(), "O00005766"); err != nil || res.Office.Scope != ScopeSIR || text(res.Office.Province) != "Rioja, La" {
		t.Errorf("office only in the SIR list = %+v, %v", res, err)
	}
}

func TestGetReportsSIRConflictsBetweenLists(t *testing.T) {
	const listed, unlisted = "O00000672", "O00000318"
	for _, tt := range []struct {
		name, code, marked string // marked is B_SIR in the administration list
		sir                string
		warning            string
		mentions           []string
	}{
		{"in both", listed, "S", "true", "", nil},
		{"only in the SIR list", listed, "N", "false", "sir_status_conflict", []string{"oficinas-sir", "oficinas-eell", "B_SIR = N"}},
		{"not published by the administration", listed, "", "<nil>", "", nil},
		{"only marked by the administration", unlisted, "S", "true", "not_in_sir_list", []string{"SIR list does not include it"}},
		{"in neither", unlisted, "N", "false", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			file := "Listado Oficinas EELL.xlsx"
			if tt.code == unlisted {
				file = "Listado Oficinas AGE.xlsx"
			}
			row := []string{tt.code, "Registro", "3", "1", "L01280796", "Ayuntamiento de Madrid", "", "", "S", "S", "N", "N", tt.marked, "V"}
			relations := dir3test.Data(dir3test.RelationHeader, []string{tt.code, "Registro", "LA0000812", "Intervención General"})
			srv.File(file).Body = dir3test.XLSX(dir3test.Legend, dir3test.Data(dir3test.OfficeHeader, row), relations)
			res, err := c.Get(context.Background(), tt.code)
			if err != nil {
				t.Fatal(err)
			}
			got := "<nil>"
			if res.Office.SIR != nil {
				got = fmt.Sprint(*res.Office.SIR)
			}
			if got != tt.sir {
				t.Errorf("sir = %s, want %s", got, tt.sir)
			}
			message := ""
			for _, w := range res.Warnings {
				if w.Code == "sir_status_conflict" || w.Code == "not_in_sir_list" {
					if w.Code != tt.warning {
						t.Errorf("unexpected warning %+v", w)
					}
					message += w.Message
				}
			}
			if (message != "") != (tt.warning != "") {
				t.Errorf("warnings = %+v, want %q", res.Warnings, tt.warning)
			}
			for _, m := range tt.mentions {
				if !strings.Contains(message, m) {
					t.Errorf("%q does not mention %q", message, m)
				}
			}
		})
	}
}

func TestUnknownCodesAreNotFound(t *testing.T) {
	c, _ := newTestClient(t)
	for _, code := range []string{"L00000000", "GE0000000", "O99999999"} {
		var nf *NotFoundError
		if _, err := c.Get(context.Background(), code); !errors.As(err, &nf) {
			t.Errorf("get %s: %v", code, err)
		}
	}
	var nf *NotFoundError
	if _, err := c.Tree(context.Background(), TreeQuery{Code: "GE0000000", Limit: 1}); !errors.As(err, &nf) {
		t.Errorf("tree: %v", err)
	}
	if _, err := c.Tree(context.Background(), TreeQuery{Code: "J00023086", Limit: 1}); !errors.As(err, &nf) || !strings.Contains(nf.Message, "1 units name it") {
		t.Errorf("unlisted parent: %v", err)
	}
}

func TestTree(t *testing.T) {
	tests := []struct {
		code, ancestors, children string
		complete                  bool
		warning                   string
	}{
		{"EA0008567", "EA9999999", "EA0054947 EA0001296", true, ""},
		{"LA0000812", "LA9999999 L01280796", "", true, ""},
		{"EA9999999", "", "EA0008567", true, ""},
		{"GE0013742", "EA9999999 EA0008567 EA0001296", "", true, ""},
		{"GA0000001", "I99999999 I99999996", "", true, ""},
		{"J00036207", "", "", false, "self_parent"},
		{"J00023358", "", "", false, "parent_not_listed"},
		{"J00000001", "J00000002", "J00000002", false, "hierarchy_cycle"},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			c, _ := newTestClient(t)
			res, err := c.Tree(context.Background(), TreeQuery{Code: tt.code, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if nodeCodes(res.Ancestors) != tt.ancestors || nodeCodes(res.Children.Units) != tt.children || res.AncestorsComplete != tt.complete || res.Unit.Code != tt.code {
				t.Errorf("tree = %+v", res)
			}
			if tt.warning != "" && !codes(res.Warnings)[tt.warning] {
				t.Errorf("warnings = %v", res.Warnings)
			}
		})
	}
}

func TestTreeDisclosesChildrenOfOtherWorkbooks(t *testing.T) {
	for code, want := range map[string]bool{
		"EA0008567": true,  // chambers depend on state units
		"I99999996": true,  // local action groups depend on institutional units
		"L01280796": false, // search finds nothing else by default
		"GA0000001": false, // nothing depends on a group
	} {
		c, _ := newTestClient(t)
		res, err := c.Tree(context.Background(), TreeQuery{Code: code, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		message := ""
		for _, w := range res.Warnings {
			if w.Code == "organic_children_only" {
				message = w.Message
			}
		}
		if (message != "") != want || want && !strings.Contains(message, "search --parent "+code) {
			t.Errorf("%s: warnings = %+v", code, res.Warnings)
		}
	}
}

func TestClimbStopsAtLongChains(t *testing.T) {
	rows := map[string]treeRow{}
	for i := range 200 {
		rows[fmt.Sprint(i)] = treeRow{TreeNode{Code: fmt.Sprint(i)}, fmt.Sprint(i + 1)}
	}
	chain, complete, warnings := climb(rows, "0", "1")
	if len(chain) != maxAncestors || complete || !codes(warnings)["hierarchy_too_deep"] {
		t.Fatalf("%d ancestors, complete %v, %v", len(chain), complete, warnings)
	}
}

func TestOffices(t *testing.T) {
	tests := []struct {
		name string
		q    OfficesQuery
		want string
	}{
		{"grouped by office", OfficesQuery{}, "O00003388 O00000672 O00005766 O00002799 O00005000"},
		{"typed province", OfficesQuery{Province: "a coruña"}, "O00002799"},
		{"published province", OfficesQuery{Province: "Coruña, A"}, "O00002799"},
		{"INE code", OfficesQuery{Province: "03"}, "O00005000"},
		{"joined province", OfficesQuery{Province: "Alacant/Alicante"}, "O00005000"},
		{"article", OfficesQuery{Province: "rioja", Community: "Rioja, La"}, "O00005766"},
		{"short community", OfficesQuery{Community: "Madrid"}, "O00000672"},
		{"contradictory places", OfficesQuery{Province: "Madrid", Community: "Galicia"}, ""},
		{"served unit", OfficesQuery{Unit: "la0000812"}, "O00000672"},
		{"name", OfficesQuery{Query: "correos ares"}, "O00002799"},
		{"administration list", OfficesQuery{Scope: "oficinas-eell"}, "O00000672 O00000999"},
		{"only SIR", OfficesQuery{Scope: "oficinas-eell", SIROnly: true}, "O00000672"},
		{"responsible unit", OfficesQuery{Scope: "oficinas-eell", Unit: "L01280730"}, "O00000999"},
		{"related unit", OfficesQuery{Scope: "oficinas-eell", Unit: "LA0000812"}, "O00000672"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			tt.q.Limit = 10
			res, err := c.Offices(context.Background(), tt.q)
			if err != nil || officeCodes(res.Offices) != tt.want || res.Offices == nil || srv.Hits.Load() != 2 {
				t.Fatalf("offices = %+v, %v after %d requests", res, err, srv.Hits.Load())
			}
		})
	}
}

func TestServedUnitsAreCapped(t *testing.T) {
	c, srv := newTestClient(t)
	var rows [][]string
	for i := range servedUnitsInList + 5 {
		rows = append(rows, []string{"O00027565", "Registro Virtual", fmt.Sprintf("J%08d", i), "Juzgado", "Administración de Justicia", "Aragón", "Teruel"})
	}
	srv.File("Listado de oficinas SIR.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.SIRHeader, rows...))
	res, err := c.Offices(context.Background(), OfficesQuery{Limit: 1})
	if err != nil || len(res.Offices) != 1 {
		t.Fatalf("%+v, %v", res, err)
	}
	if o := res.Offices[0]; len(o.ServedUnits) != servedUnitsInList || *o.ServedUnitCount != servedUnitsInList+5 || !o.ServedUnitsTruncated {
		t.Errorf("office = %+v", o)
	}
}

func TestValidationHappensBeforeIO(t *testing.T) {
	c, srv := newTestClient(t)
	ctx := context.Background()
	search := func(q SearchQuery) func() error {
		return func() error { q.Limit = max(q.Limit, 1); _, err := c.Search(ctx, q); return err }
	}
	offices := func(q OfficesQuery) func() error {
		return func() error { q.Limit = 1; _, err := c.Offices(ctx, q); return err }
	}
	get := func(code string) func() error { return func() error { _, err := c.Get(ctx, code); return err } }
	nif := func(n string) func() error {
		return func() error { _, err := c.NIF(ctx, NIFQuery{NIF: n, Limit: 1}); return err }
	}
	tree := func(code string) func() error {
		return func() error { _, err := c.Tree(ctx, TreeQuery{Code: code, Limit: 1}); return err }
	}
	for name, call := range map[string]func() error{
		"empty search":             search(SearchQuery{}),
		"one letter":               search(SearchQuery{Query: "a"}),
		"punctuation":              search(SearchQuery{Query: "..."}),
		"BiDi":                     search(SearchQuery{Query: "ab\u202ecd"}),
		"too long":                 search(SearchQuery{Query: strings.Repeat("a", 101)}),
		"bad scope":                search(SearchQuery{Query: "ab", Scopes: []string{"mars"}}),
		"office scope in search":   search(SearchQuery{Query: "ab", Scopes: []string{ScopeSIR}}),
		"bad limit":                search(SearchQuery{Query: "ab", Limit: MaxLimit + 1}),
		"bad offset":               search(SearchQuery{Query: "ab", Offset: -1}),
		"unknown province":         search(SearchQuery{Query: "ab", Province: "Narnia"}),
		"province with wrong list": search(SearchQuery{Query: "ab", Province: "Madrid", Scopes: []string{"age"}}),
		"unknown type":             search(SearchQuery{Query: "ab", Type: "XX"}),
		"type with wrong list":     search(SearchQuery{Query: "ab", Type: "AY", Scopes: []string{"gal"}}),
		"office as parent":         search(SearchQuery{Parent: "O00000318"}),
		"parent in another list":   search(SearchQuery{Parent: "L01280796", Scopes: []string{"age"}}),
		"justice has no invoicing": search(SearchQuery{Parent: "J00024001", Scopes: []string{"ugep"}}),
		"short code":               get("L0128079"),
		"path as code":             get("../../etc"),
		"unknown prefix":           get("Z00000001"),
		"personal number":          nif("12345678Z"),
		"NIE":                      nif("X1234567L"),
		"personal number K":        nif("K1234567W"),
		"empty nif":                nif(""),
		"tree of an office":        tree("O00000318"),
		"unknown office list":      offices(OfficesQuery{Scope: "age"}),
		"province needs SIR":       offices(OfficesQuery{Scope: "oficinas-age", Province: "Madrid"}),
		"unknown community":        offices(OfficesQuery{Community: "Atlantis"}),
		"unit is an office":        offices(OfficesQuery{Unit: "O00000318"}),
		"unknown dataset":          func() error { _, err := c.Datasets(ctx, DatasetsQuery{Scopes: []string{"x"}}); return err },
	} {
		var bad *ValidationError
		if err := call(); !errors.As(err, &bad) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if srv.Hits.Load() != 0 {
		t.Fatalf("invalid input made %d requests", srv.Hits.Load())
	}
}

func TestOneFailedWorkbookFailsTheSearch(t *testing.T) {
	c, srv := newTestClient(t)
	srv.File("Listado Unidades CCAA.xlsx").Body = []byte("blocked")
	var up *UpstreamError
	if _, err := c.Search(context.Background(), SearchQuery{Query: "alicante", Limit: 1}); !errors.As(err, &up) || !strings.Contains(up.Message, "ccaa") {
		t.Fatalf("err = %v", err)
	}
}

func TestEveryTerritoryHasOneCode(t *testing.T) {
	if len(provinceNames) != 52 || len(communityNames) != 19 {
		t.Fatalf("%d provinces, %d communities", len(provinceNames), len(communityNames))
	}
	for idx, names := range map[*territoryIndex]map[string]string{&provinces: provinceNames, &communities: communityNames} {
		for want, spellings := range names {
			for _, s := range append(strings.Split(spellings, "/"), spellings, want) {
				if got, ok := idx.code(s); !ok || got != want {
					t.Errorf("%q = %s, want %s", s, got, want)
				}
			}
		}
	}
}
