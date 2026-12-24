package dir3

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Workbook kinds.
const (
	KindUnits     = "units"
	KindEntities  = "entities"
	KindInvoicing = "invoicing"
	KindOffices   = "offices"
	KindSIR       = "sir_offices"
	KindCatalog   = "catalog"
	KindTemplate  = "template"
	KindOther     = "other"
)

// ScopeSIR is the list of offices connected to the registry interchange system.
const ScopeSIR = "oficinas-sir"

type scopeDef struct{ name, kind string }

// scopeDefs lists every workbook that this package can read, in display order.
var scopeDefs = []scopeDef{
	{"age", KindUnits},
	{"ccaa", KindUnits},
	{"eell", KindUnits},
	{"universidades", KindUnits},
	{"justicia", KindUnits},
	{"instituciones", KindUnits},
	{"camaras", KindEntities},
	{"gal", KindEntities},
	{"ugep-age", KindInvoicing},
	{"ugep-ccaa", KindInvoicing},
	{"ugep-eell", KindInvoicing},
	{"ugep-universidades", KindInvoicing},
	{"ugep-instituciones", KindInvoicing},
	{ScopeSIR, KindSIR},
	{"oficinas-age", KindOffices},
	{"oficinas-ccaa", KindOffices},
	{"oficinas-eell", KindOffices},
	{"oficinas-universidades", KindOffices},
	{"oficinas-justicia", KindOffices},
	{"oficinas-instituciones", KindOffices},
}

func scopesOf(kinds ...string) []string {
	var out []string
	for _, d := range scopeDefs {
		if slices.Contains(kinds, d.kind) {
			out = append(out, d.name)
		}
	}
	return out
}

func kindOf(scope string) string {
	for _, d := range scopeDefs {
		if d.name == scope {
			return d.kind
		}
	}
	return ""
}

var (
	// UnitScopes are searched by default: units, chambers of commerce, and local action groups.
	UnitScopes = scopesOf(KindUnits, KindEntities)
	// InvoicingScopes hold the FACe invoicing units (UGEP); "ugep" selects them all.
	InvoicingScopes = scopesOf(KindInvoicing)
	// SearchScopes are the values accepted by unit searches.
	SearchScopes = append(append(slices.Clone(UnitScopes), InvoicingScopes...), ScopeGroupInvoicing)
	// OfficeScopes are the values accepted by office searches.
	OfficeScopes = scopesOf(KindSIR, KindOffices)
	// AllScopes are the values accepted by Datasets.
	AllScopes = scopesOf(KindUnits, KindEntities, KindInvoicing, KindSIR, KindOffices)
)

// ScopeGroupInvoicing selects every invoicing workbook.
const ScopeGroupInvoicing = "ugep"

// expandScopes validates scope names, expands "ugep", and removes repetitions.
func expandScopes(names, allowed, fallback []string) ([]string, error) {
	if len(names) == 0 {
		return slices.Clone(fallback), nil
	}
	var out []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, n := range names {
		if !slices.Contains(allowed, n) {
			return nil, &ValidationError{Message: "scope must be one of: " + strings.Join(allowed, ", ")}
		}
		if n == ScopeGroupInvoicing {
			for _, s := range InvoicingScopes {
				add(s)
			}
			continue
		}
		add(n)
	}
	return out, nil
}

// CodePattern is the shape of every published DIR3 code: nine characters.
const CodePattern = `^([A-Za-z][0-9]{8}|[A-Za-z]{2}[0-9]{7})$`

var codeRe = regexp.MustCompile(`^([A-Z][0-9]{8}|[A-Z]{2}[0-9]{7})$`)

// codeScopes maps a code prefix to the workbooks that publish it. Each unit prefix
// appears in exactly one workbook.
var codeScopes = map[string][]string{
	"E": {"age"}, "EA": {"age"},
	"A": {"ccaa"},
	"L": {"eell"}, "LA": {"eell"},
	"U":  {"universidades"},
	"J":  {"justicia"},
	"I":  {"instituciones"},
	"CC": {"camaras"},
	"GA": {"gal"},
	"GE": InvoicingScopes,
	"O":  OfficeScopes,
}

func codePrefix(code string) string { return strings.TrimRight(code, "0123456789") }

// parseCode normalizes a code and returns the workbooks that can contain it.
func parseCode(name, raw string) (string, []string, error) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if !codeRe.MatchString(code) {
		return "", nil, &ValidationError{Message: name + " must be a 9-character DIR3 code such as L01280796, EA0008567, GE0013742, or O00000318"}
	}
	scopes, ok := codeScopes[codePrefix(code)]
	if !ok {
		return "", nil, &ValidationError{Message: fmt.Sprintf("%s has an unknown DIR3 prefix %q; known prefixes: E, EA, A, L, LA, U, J, I, CC, GA, GE, O", name, codePrefix(code))}
	}
	return code, scopes, nil
}

// invoicingScopeFor returns the invoicing workbook whose units answer to the given unit
// scope. Justice publishes none.
func invoicingScopeFor(unitScope string) (string, bool) {
	s := "ugep-" + unitScope
	return s, slices.Contains(InvoicingScopes, s)
}
