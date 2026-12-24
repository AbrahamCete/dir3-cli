package dir3

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	maxZipEntries   = 64
	maxSheetBytes   = 48 << 20
	maxStringsBytes = 16 << 20
	maxPartBytes    = 1 << 20 // workbook.xml and its relationships
	maxSheets       = 32
	maxColumns      = 256 // columns beyond this one are ignored; DIR3 uses 19
	maxHeaderRows   = 20
	ctxCheckTokens  = 1 << 12
)

type sheetRef struct{ name, path string }

// workbook reads an XLSX file held in memory. Sheets are streamed; only the shared
// strings are kept.
type workbook struct {
	files   map[string]*zip.File
	sheets  []sheetRef
	strings []string
}

func openWorkbook(ctx context.Context, body []byte) (*workbook, error) {
	if !bytes.HasPrefix(body, []byte("PK\x03\x04")) {
		return nil, &formatError{"the file is not an XLSX workbook"}
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, &formatError{"the XLSX container is damaged"}
	}
	if len(zr.File) > maxZipEntries {
		return nil, &formatError{"the XLSX container has too many entries"}
	}
	wb := &workbook{files: make(map[string]*zip.File, len(zr.File))}
	for _, f := range zr.File {
		if _, dup := wb.files[f.Name]; dup {
			return nil, &formatError{"the XLSX container repeats an entry"}
		}
		wb.files[f.Name] = f
	}
	if err := wb.readSheetList(ctx); err != nil {
		return nil, err
	}
	return wb, wb.readStrings(ctx)
}

// open returns a capped reader for one entry. The declared size is checked first and the
// real size while reading.
func (wb *workbook) open(name string, limit int64) (io.ReadCloser, error) {
	f, ok := wb.files[name]
	if !ok {
		return nil, &formatError{"the XLSX container lacks " + path.Base(name)}
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, errBodyTooLarge
	}
	rc, err := f.Open()
	if err != nil {
		return nil, &formatError{"an XLSX entry cannot be read"}
	}
	return struct {
		io.Reader
		io.Closer
	}{newCappedReader(rc, limit), rc}, nil
}

// xmlReader checks the context and the nesting depth while it streams tokens.
type xmlReader struct {
	*xml.Decoder
	ctx   context.Context
	n     int
	depth int
}

func newXMLReader(ctx context.Context, r io.Reader) *xmlReader {
	return &xmlReader{Decoder: xml.NewDecoder(&tokenLimiter{r: r}), ctx: ctx}
}

func (x *xmlReader) next() (xml.Token, error) {
	if x.n++; x.n%ctxCheckTokens == 0 {
		if err := x.ctx.Err(); err != nil {
			return nil, err
		}
	}
	tok, err := x.Token()
	switch tok.(type) {
	case xml.StartElement:
		if x.depth++; x.depth > maxXMLDepth {
			return nil, errXMLDepth
		}
	case xml.EndElement:
		x.depth--
	case xml.Directive:
		return nil, errXMLDoctype
	}
	return tok, err
}

// walk streams the tokens of one entry until the end of the document or an error.
func (wb *workbook) walk(ctx context.Context, name string, limit int64, fn func(xml.Token) error) error {
	rc, err := wb.open(name, limit)
	if err != nil {
		return err
	}
	defer rc.Close()
	x := newXMLReader(ctx, rc)
	for {
		tok, err := x.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = fn(tok)
		}
		if err != nil {
			return xmlError(err)
		}
	}
}

// xmlError keeps limits, cancellation, and format errors, and hides parser details.
func xmlError(err error) error {
	var bad *formatError
	if errors.As(err, &bad) || errors.Is(err, errBodyTooLarge) || errors.Is(err, errStopSheet) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &formatError{"an XLSX entry is damaged or is not valid XML"}
}

func attr(el xml.StartElement, name string) string {
	for _, a := range el.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (wb *workbook) readSheetList(ctx context.Context) error {
	targets := map[string]string{}
	err := wb.walk(ctx, "xl/_rels/workbook.xml.rels", maxPartBytes, func(tok xml.Token) error {
		el, ok := tok.(xml.StartElement)
		if ok && el.Name.Local == "Relationship" && strings.HasSuffix(attr(el, "Type"), "/worksheet") && attr(el, "TargetMode") != "External" {
			target := attr(el, "Target")
			if !strings.HasPrefix(target, "/") {
				target = "xl/" + target
			}
			targets[attr(el, "Id")] = strings.TrimPrefix(path.Clean(target), "/")
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = wb.walk(ctx, "xl/workbook.xml", maxPartBytes, func(tok xml.Token) error {
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "sheet" {
			return nil
		}
		// "id" is the relationship; the sheet number is a different attribute, "sheetId".
		if target := targets[attr(el, "id")]; target != "" {
			wb.sheets = append(wb.sheets, sheetRef{name: attr(el, "name"), path: target})
		}
		if len(wb.sheets) > maxSheets {
			return &formatError{"the workbook has too many sheets"}
		}
		return nil
	})
	if err == nil && len(wb.sheets) == 0 {
		err = &formatError{"the workbook has no sheets"}
	}
	return err
}

// textCollector joins the <t> runs of one string item and skips phonetic guides (<rPh>).
type textCollector struct {
	buf      strings.Builder
	inText   bool
	phonetic int
}

func (c *textCollector) token(tok xml.Token) {
	switch t := tok.(type) {
	case xml.StartElement:
		switch t.Name.Local {
		case "t":
			c.inText = c.phonetic == 0
		case "rPh":
			c.phonetic++
		}
	case xml.EndElement:
		switch t.Name.Local {
		case "t":
			c.inText = false
		case "rPh":
			c.phonetic--
		}
	case xml.CharData:
		if c.inText {
			c.buf.Write(t)
		}
	}
}

func (c *textCollector) take() string {
	s := c.buf.String()
	*c = textCollector{}
	return s
}

func (wb *workbook) readStrings(ctx context.Context) error {
	const name = "xl/sharedStrings.xml"
	if wb.files[name] == nil {
		return nil // a workbook may use inline strings only
	}
	var text textCollector
	return wb.walk(ctx, name, maxStringsBytes, func(tok xml.Token) error {
		text.token(tok)
		if el, ok := tok.(xml.EndElement); ok && el.Name.Local == "si" {
			wb.strings = append(wb.strings, cleanText(text.take()))
		}
		return nil
	})
}

// cleanText trims a cell and folds inner line breaks, tabs, and repeated spaces.
func cleanText(s string) string {
	if !strings.ContainsAny(s, "\t\n\r\u00a0") && !strings.Contains(s, "  ") && !strings.HasPrefix(s, " ") && !strings.HasSuffix(s, " ") {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}

// columnIndex converts a cell reference such as "AB12" to a zero-based column.
func columnIndex(ref string) (int, bool) {
	col, i := 0, 0
	for ; i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z'; i++ {
		if i == 3 {
			return 0, false
		}
		col = col*26 + int(ref[i]-'A') + 1
	}
	if i == 0 || i == len(ref) {
		return 0, false
	}
	for _, d := range ref[i:] {
		if d < '0' || d > '9' {
			return 0, false
		}
	}
	return col - 1, true
}

// errStopSheet ends a sheet early without failing.
var errStopSheet = errors.New("stop reading this sheet")

// rows streams a sheet. Cells keep the column of their reference, so omitted cells stay
// empty instead of shifting the row. The slice is reused between calls.
func (wb *workbook) rows(ctx context.Context, sheet string, fn func([]string) error) error {
	var (
		row      []string
		text     textCollector
		value    strings.Builder
		cellType string
		col      = -1
		inValue  bool
		inCell   bool
	)
	err := wb.walk(ctx, sheet, maxSheetBytes, func(tok xml.Token) error {
		if inCell && cellType == "inlineStr" {
			text.token(tok)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				row, col = row[:0], -1
			case "c":
				inCell, cellType = true, attr(t, "t")
				if ref := attr(t, "r"); ref != "" {
					n, ok := columnIndex(ref)
					if !ok {
						return &formatError{"a sheet has an invalid cell reference"}
					}
					col = n
				} else {
					col++ // the reference is optional: the cell follows the previous one
				}
			case "v":
				inValue = inCell
			}
		case xml.CharData:
			if inValue {
				value.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inValue = false
			case "c":
				inCell = false
				s, err := wb.cellText(cellType, value.String(), text.take())
				value.Reset()
				if err != nil {
					return err
				}
				if s == "" || col >= maxColumns {
					return nil
				}
				for len(row) <= col {
					row = append(row, "")
				}
				row[col] = s
			case "row":
				return fn(row)
			case "sheetData":
				return errStopSheet
			}
		}
		return nil
	})
	if errors.Is(err, errStopSheet) {
		return nil
	}
	return err
}

func (wb *workbook) cellText(cellType, value, inline string) (string, error) {
	switch cellType {
	case "s":
		if value == "" {
			return "", nil
		}
		i, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || i < 0 || i >= len(wb.strings) {
			return "", &formatError{"a cell points to a missing shared string"}
		}
		return wb.strings[i], nil
	case "inlineStr":
		return cleanText(inline), nil
	case "e":
		return "", nil // a formula error such as #N/A is a missing value
	}
	return cleanText(value), nil
}

// modified returns the time stored in the ZIP entry of a sheet. ZIP times have no zone.
// Some tools write the constant 1980-01-01, which means "unknown".
func (wb *workbook) modified(sheet string) (time.Time, bool) {
	f := wb.files[sheet]
	if f == nil || f.Modified.Year() <= 1980 {
		return time.Time{}, false
	}
	return f.Modified, true
}
