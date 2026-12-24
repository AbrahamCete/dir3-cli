package dir3

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

const sheetNS = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`

// rawWorkbook builds a one-sheet workbook from raw XML parts.
func rawWorkbook(sheetData, shared string, extra ...string) []byte {
	parts := map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="r"><sheets><sheet name="a" sheetId="7" r:id="rId3"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId3" Type="x/worksheet" Target="/xl/worksheets/data.xml"/></Relationships>`,
		"xl/worksheets/data.xml":     sheetNS + sheetData + `</sheetData></worksheet>`,
		"xl/sharedStrings.xml":       `<sst>` + shared + `</sst>`,
	}
	order := []string{"xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/worksheets/data.xml", "xl/sharedStrings.xml"}
	for _, name := range extra {
		parts[name] = "x"
		order = append(order, name)
	}
	return dir3test.Zip(dir3test.Modified, order, parts)
}

func readRows(body []byte) ([][]string, error) {
	ctx := context.Background()
	wb, err := openWorkbook(ctx, body)
	if err != nil {
		return nil, err
	}
	var out [][]string
	err = wb.rows(ctx, wb.sheets[0].path, func(row []string) error {
		out = append(out, append([]string{}, row...))
		return nil
	})
	return out, err
}

func TestCellsKeepTheirColumns(t *testing.T) {
	shared := `<si><t>zero</t></si><si><r><t>ri</t></r><r><t xml:space="preserve">ch </t></r><rPh><t>NO</t></rPh></si><si><t> a&amp;b
	c </t></si>`
	tests := []struct {
		name, row string
		want      []string
	}{
		{"sparse shared strings", `<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>`, []string{"zero", "", "rich"}},
		{"styled empty cell", `<row r="1"><c r="A1" s="4"/><c r="B1" t="s"><v>0</v></c></row>`, []string{"", "zero"}},
		{"inline strings", `<row r="1"><c r="B1" t="inlineStr"><is><r><t>in</t></r><r><t>line</t></r></is></c></row>`, []string{"", "inline"}},
		{"numbers and formulas", `<row r="1"><c r="A1"><v>12</v></c><c r="B1" t="str"><f>X()</f><v>txt</v></c><c r="C1" t="e"><v>#N/A</v></c></row>`, []string{"12", "txt"}},
		{"missing references", `<row><c t="s"><v>0</v></c><c r="D1"><v>4</v></c><c><v>5</v></c></row>`, []string{"zero", "", "", "4", "5"}},
		{"two-letter column", `<row r="1"><c r="AB1"><v>x</v></c></row>`, append(make([]string, 27), "x")},
		{"whitespace folded", `<row r="1"><c r="A1" t="s"><v>2</v></c></row>`, []string{"a&b c"}},
		{"far column ignored", `<row r="1"><c r="A1"><v>1</v></c><c r="XFD1"><v>9</v></c></row>`, []string{"1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := readRows(rawWorkbook(tt.row, shared))
			if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0], tt.want) {
				t.Fatalf("rows = %q, %v; want %q", rows, err, tt.want)
			}
		})
	}
}

func TestDamagedWorkbooksAreRejected(t *testing.T) {
	many := make([]string, maxZipEntries)
	for i := range many {
		many[i] = fmt.Sprintf("extra/%d", i)
	}
	good := rawWorkbook(`<row r="1"/>`, "")
	for name, body := range map[string][]byte{
		"not a zip":            []byte("<html>"),
		"truncated":            good[:len(good)-30],
		"too many entries":     rawWorkbook("", "", many...),
		"repeated entry":       rawWorkbook("", "", "xl/workbook.xml"),
		"missing parts":        dir3test.Zip(time.Now(), []string{"a"}, map[string]string{"a": "b"}),
		"bad reference":        rawWorkbook(`<row r="1"><c r="1A"><v>1</v></c></row>`, ""),
		"missing string":       rawWorkbook(`<row r="1"><c r="A1" t="s"><v>5</v></c></row>`, ""),
		"negative string":      rawWorkbook(`<row r="1"><c r="A1" t="s"><v>-1</v></c></row>`, ""),
		"mismatched tags":      rawWorkbook(`<row r="1"></c>`, ""),
		"document type":        rawWorkbook("", `<!DOCTYPE x [<!ENTITY a "b">]>`),
		"undefined XML entity": rawWorkbook("", `<si><t>&a;</t></si>`),
	} {
		_, err := readRows(body)
		var bad *formatError
		if !errors.As(err, &bad) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestDecompressionLimits(t *testing.T) {
	bomb := strings.Repeat(" ", maxStringsBytes)
	if _, err := readRows(rawWorkbook("", bomb)); !errors.Is(err, errBodyTooLarge) {
		t.Errorf("shared strings: %v", err)
	}
	if _, err := readRows(rawWorkbook(strings.Repeat(" ", maxSheetBytes), "")); !errors.Is(err, errBodyTooLarge) {
		t.Errorf("sheet: %v", err)
	}
	if _, err := newCappedReaderText("12345", 4); !errors.Is(err, errBodyTooLarge) {
		t.Errorf("a size that is larger than declared: %v", err)
	}
	if s, err := newCappedReaderText("1234", 4); err != nil || s != "1234" {
		t.Errorf("exact limit: %q, %v", s, err)
	}
}

func newCappedReaderText(s string, limit int64) (string, error) {
	b, err := readAllCapped(strings.NewReader(s), -1, limit)
	return string(b), err
}

func TestScanStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	body := rawWorkbook(strings.Repeat(`<row r="1"><c r="A1"><v>1</v></c></row>`, 5000), "")
	wb, err := openWorkbook(ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	err = wb.rows(ctx, wb.sheets[0].path, func([]string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDatasetDateComesFromTheDataSheet(t *testing.T) {
	const name = "Listado Unidades EELL.xlsx"
	row := []string{"L01280796", "Ayuntamiento de Madrid", "3", "AY", "1", "28", "Madrid", "LA9999999", "Entidades Locales", "L01280796", "", "N", "", "", "V"}
	for _, tt := range []struct {
		year        int
		date        string
		stale, none bool
	}{{2026, "2026-06-01", false, false}, {2025, "2025-06-01", true, false}, {1980, "<nil>", false, true}} {
		c, srv := newTestClient(t)
		at := time.Date(tt.year, 6, 1, 10, 0, 0, 0, time.UTC)
		srv.File(name).Body = dir3test.XLSXAt(at, dir3test.Legend, dir3test.Data(dir3test.LocalHeader, row))
		res, err := c.Get(context.Background(), "L01280796")
		if err != nil {
			t.Fatal(err)
		}
		w := codes(res.Warnings)
		if text(res.DatasetDate) != tt.date || w["stale_dataset"] != tt.stale || w["dataset_date_unknown"] != tt.none {
			t.Errorf("%d: date %s, warnings %v", tt.year, text(res.DatasetDate), w)
		}
	}
}

func TestInlineWorkbookAndBadRows(t *testing.T) {
	c, srv := newTestClient(t)
	data := dir3test.Data(dir3test.SimpleHeader,
		[]string{"GA0000001", "Uno", "5", "I99999996", "Grupos", "V"}, []string{"total", "1"}, []string{"", ""})
	data.Inline = true
	srv.File("Listados Grupos Accion Local-xslx.xlsx").Body = dir3test.XLSX(data)
	res, err := c.Get(context.Background(), "GA0000001")
	if err != nil || res.Unit.Name != "Uno" || !codes(res.Warnings)["unrecognized_rows"] {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestUnexpectedColumnsAreAnError(t *testing.T) {
	noParent := append([]string{}, dir3test.UnitHeader...)
	noParent[5] = "SOMETHING"
	for name, sheet := range map[string]dir3test.Sheet{
		"legend only": dir3test.Legend,
		"no parent":   dir3test.Data(noParent, []string{"U00100001", "x"}),
		"no rows":     dir3test.Data(dir3test.UnitHeader),
	} {
		c, srv := newTestClient(t)
		srv.File("Listado Unidades Universidades.xlsx").Body = dir3test.XLSX(sheet)
		var up *UpstreamError
		if _, err := c.Get(context.Background(), "U00100001"); !errors.As(err, &up) || !strings.Contains(up.Message, "unexpected format") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSplitFusedStatus(t *testing.T) {
	for in, want := range map[string][2]string{
		"Autoridad Portuaria de AlicanteV": {"Autoridad Portuaria de Alicante", "V"},
		"GISAE":                            {"GISA", "E"},
		"Sin estado":                       {"Sin estado", ""},
		"":                                 {"", ""},
	} {
		if name, status := splitFusedStatus(in); name != want[0] || status != want[1] {
			t.Errorf("%q = %q, %q", in, name, status)
		}
	}
}
