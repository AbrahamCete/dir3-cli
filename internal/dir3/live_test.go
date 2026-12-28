package dir3

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// live shares one client, so that each workbook is downloaded once.
var live = NewClient()

func liveContext(t *testing.T) context.Context {
	t.Helper()
	if os.Getenv("DIR3_LIVE") != "1" {
		t.Skip("set DIR3_LIVE=1 to query the PAE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func TestLiveEveryWorkbook(t *testing.T) {
	ctx := liveContext(t)
	res, err := live.Datasets(ctx, DatasetsQuery{Scopes: AllScopes})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, d := range res.Datasets {
		if d.Scope == nil {
			if d.Kind == KindOther {
				t.Errorf("unclassified workbook: %s", d.File)
			}
			continue
		}
		found[*d.Scope] = true
		if d.Rows == nil || *d.Rows < 20 || d.DatasetDate == nil || *d.DatasetDate < "2025" {
			t.Errorf("%s: rows %v, date %s", d.File, d.Rows, text(d.DatasetDate))
			continue
		}
		t.Logf("%-22s id %-6s %s %6d rows  %s", *d.Scope, d.ElementID, *d.DatasetDate, *d.Rows, d.File)
	}
	if len(found) != len(AllScopes) {
		t.Errorf("found %d of %d scopes", len(found), len(AllScopes))
	}
	if codes(res.Warnings)["unrecognized_rows"] {
		t.Errorf("warnings = %v", res.Warnings)
	}
}

func TestLiveSearchGetAndNIF(t *testing.T) {
	ctx := liveContext(t)
	res, err := live.Search(ctx, SearchQuery{Query: "ayuntamiento de madrid", Limit: 5})
	if err != nil || len(res.Units) == 0 || res.Units[0].Code != "L01280796" {
		t.Fatalf("search = %+v, %v", res, err)
	}
	got, err := live.Get(ctx, "L01280796")
	if err != nil || text(got.Unit.NIF) != "P2807900B" || text(got.Unit.ParentName) != "Entidades Locales" || text(got.Unit.ProvinceCode) != "28" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	nif, err := live.NIF(ctx, NIFQuery{NIF: "P2807900B", Scopes: []string{"eell"}, Limit: 1})
	if err != nil || len(nif.Units) != 1 || nif.Units[0].Code != "L01280796" {
		t.Fatalf("nif = %+v, %v", nif, err)
	}
	t.Logf("%d units match the name; %d share its NIF", res.TotalMatched, nif.TotalMatched)
}

// The local workbook publishes no province for any comarca.
func TestLiveProvinceOmitsComarcas(t *testing.T) {
	ctx := liveContext(t)
	res, err := live.Search(ctx, SearchQuery{Query: "comarca", Province: "Zaragoza", Limit: 5})
	if err != nil || !codes(res.Warnings)["units_without_province"] || !codes(res.Warnings)["province_limited_to_local"] {
		t.Fatalf("search = %+v, %v", res, err)
	}
	t.Logf("%d matches; warnings: %+v", res.TotalMatched, res.Warnings)
}

// These records are published with contradictions. If the PAE corrects them, choose others.
func TestLivePublishedContradictions(t *testing.T) {
	ctx := liveContext(t)
	got, err := live.Get(ctx, "O00025704")
	if err != nil || got.Office.SIR == nil || *got.Office.SIR || !codes(got.Warnings)["sir_status_conflict"] {
		t.Errorf("office = %+v, %v", got, err)
	}
	nif, err := live.NIF(ctx, NIFQuery{NIF: "P3148400W", Limit: 1})
	if err != nil || nif.TotalMatched == 0 {
		t.Errorf("nif = %+v, %v", nif, err)
	}
}

func TestLiveInvoicingAndTree(t *testing.T) {
	ctx := liveContext(t)
	inv, err := live.Search(ctx, SearchQuery{Query: "autoridad portuaria", Scopes: []string{"ugep-age"}, Limit: 1})
	if err != nil || len(inv.Units) != 1 {
		t.Fatalf("invoicing = %+v, %v", inv, err)
	}
	u := inv.Units[0]
	if text(u.StatusCode) != "V" || strings.HasSuffix(text(u.ResponsibleName), "V") {
		t.Errorf("the fused column was not separated: %+v", u)
	}
	tree, err := live.Tree(ctx, TreeQuery{Code: u.Code, Limit: 5})
	if err != nil || !tree.AncestorsComplete || len(tree.Ancestors) < 2 || tree.Ancestors[0].Code != "EA9999999" {
		t.Fatalf("tree = %+v, %v", tree, err)
	}
	root, err := live.Tree(ctx, TreeQuery{Code: "LA9999999", Limit: 1})
	if err != nil || root.Children.TotalMatched < 8000 {
		t.Fatalf("local root = %+v, %v", root, err)
	}
	t.Logf("%s hangs from %s; %d local entities", u.Code, nodeCodes(tree.Ancestors), root.Children.TotalMatched)
}

func TestLiveOfficesInEveryProvince(t *testing.T) {
	ctx := liveContext(t)
	links, err := live.links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byProvince, byCommunity := map[string]map[string]bool{}, map[string]bool{}
	err = live.newBatch().scan(ctx, links, ScopeSIR, func(r record) {
		province, ok := provinces.code(r.get(colSIRProvince))
		community, ok2 := communities.code(r.get(colSIRCommunity))
		if !ok || !ok2 {
			t.Errorf("unknown place: %q, %q", r.get(colSIRProvince), r.get(colSIRCommunity))
			return
		}
		if byProvince[province] == nil {
			byProvince[province] = map[string]bool{}
		}
		byProvince[province][r.get(colSIROffice)] = true
		byCommunity[community] = true
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, offices := range byProvince {
		total += len(offices)
	}
	all, err := live.Offices(ctx, OfficesQuery{Limit: 1})
	if err != nil || all.TotalMatched != total || len(byProvince) != 52 || len(byCommunity) != 19 {
		t.Fatalf("%d offices in %d provinces and %d communities; search: %+v, %v", total, len(byProvince), len(byCommunity), all, err)
	}
	coruna, err := live.Offices(ctx, OfficesQuery{Province: "A Coruña", Limit: 1})
	if err != nil || coruna.TotalMatched != len(byProvince["15"]) {
		t.Fatalf("A Coruña = %+v, %v", coruna, err)
	}
	office, err := live.Get(ctx, all.Offices[0].Code)
	if err != nil || office.Office.ResponsibleCode == nil || office.Office.Province == nil {
		t.Fatalf("office = %+v, %v", office, err)
	}
	t.Logf("%d SIR offices", total)
}
