package dir3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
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

// Small workbooks can expand to tokens that cost gigabytes in encoding/xml. They must fail
// before the parser builds them.
func TestXMLBombsFailWithLittleMemory(t *testing.T) {
	const size = 40 << 20
	attrs := func(n int) string { return "<a" + strings.Repeat(` b=""`, n/5) + "/>" }
	nested := func(n int) string { return strings.Repeat("<a>", n/3) }
	for _, tt := range []struct {
		name, sheet, shared, want string
	}{
		{"attributes in a sheet", attrs(size), "", "oversized XML token"},
		{"attributes in the shared strings", "", attrs(maxStringsBytes / 2), "oversized XML token"},
		{"nesting in a sheet", nested(size), "", "nested too deeply"},
		{"nesting in the shared strings", "", nested(maxStringsBytes / 2), "nested too deeply"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := rawWorkbook(tt.sheet, tt.shared)
			if len(body) > 256<<10 {
				t.Fatalf("the workbook has %d bytes; the attack needs a small file", len(body))
			}
			c, srv := newTestClient(t)
			srv.File("Listado Unidades EELL.xlsx").Body = body
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := c.Get(context.Background(), "L01280796")
			runtime.ReadMemStats(&after)
			var up *UpstreamError
			if !errors.As(err, &up) || !strings.Contains(up.Message, tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			// TotalAlloc never decreases, so it does not depend on the garbage collector.
			if used := after.TotalAlloc - before.TotalAlloc; used > 16<<20 {
				t.Errorf("allocated %d MiB", used>>20)
			}
		})
	}
}

func TestNestingLimit(t *testing.T) {
	// The document adds two levels: worksheet and sheetData.
	nest := func(n int) string { return strings.Repeat("<a>", n) + strings.Repeat("</a>", n) }
	if _, err := readRows(rawWorkbook(nest(maxXMLDepth-2)+strings.Repeat("<a/>", 200), "")); err != nil {
		t.Errorf("deepest accepted document: %v", err)
	}
	var bad *formatError
	if _, err := readRows(rawWorkbook(nest(maxXMLDepth-1), "")); !errors.As(err, &bad) {
		t.Errorf("one level more: %v", err)
	}
}

func TestTokenLimiter(t *testing.T) {
	const limit = maxXMLToken
	// pad makes a token of exactly n bytes.
	pad := func(open, end string, n int) string {
		return open + strings.Repeat("x", n-len(open)-len(end)) + end
	}
	short := strings.Repeat("<b/>", limit/2)
	tests := []struct {
		name, in string
		ok       bool
	}{
		{"many short tokens", short, true},
		{"longest tag", pad(`<a b="`, `"/>`, limit), true},
		{"tag too long", pad(`<a b="`, `"/>`, limit+1), false},
		{"end tag too long", pad("</a", ">", limit+1), false},
		{"longest text", "<a>" + pad("", "", limit) + "</a>", true},
		{"text too long", "<a>" + pad("", "", limit+1) + "</a>", false},
		{"longest comment", pad("<!--", "-->", limit), true},
		{"comment too long", pad("<!--", "-->", limit+1), false},
		{"longest CDATA", pad("<![CDATA[", "]]>", limit), true},
		{"CDATA too long", pad("<![CDATA[", "]]>", limit+1), false},
		{"longest instruction", pad("<?p ", "?>", limit), true},
		{"instruction too long", pad("<?p ", "?>", limit+1), false},
		{"> in double quotes does not end a tag", pad(`<a b=">'`, `"/>`, limit+1), false},
		{"> in single quotes does not end a tag", pad(`<a b='>"`, `'/>`, limit+1), false},
		{"tags in a comment do not end it", pad(`<!--><a>"'-- >`, "-->", limit+1), false},
		{"tags in CDATA do not end it", pad("<![CDATA[<a>]>]] >", "]]>", limit+1), false},
		{"> in an instruction does not end it", pad(`<?p > "`, "?>", limit+1), false},
		{"quotes in a comment do not hide its end", `<!-- " -->` + short, true},
		{"quotes in CDATA do not hide its end", `<![CDATA["<a b=']]]>` + short, true},
		{"quotes in an instruction do not hide its end", `<?p "?>` + short, true},
		{"quotes in text are plain text", `<a>"</a>` + short, true},
		{"document type", `<!DOCTYPE a>`, false},
		{"unknown section", `<![IGNORE[x]]>`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for name, r := range map[string]io.Reader{
				"whole":        strings.NewReader(tt.in),
				"byte by byte": iotest.OneByteReader(strings.NewReader(tt.in)),
			} {
				out, err := io.ReadAll(&tokenLimiter{r: r})
				var bad *formatError
				if tt.ok && (err != nil || string(out) != tt.in) || !tt.ok && !errors.As(err, &bad) {
					t.Errorf("%s: %d of %d bytes, err = %v", name, len(out), len(tt.in), err)
				}
			}
		})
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
