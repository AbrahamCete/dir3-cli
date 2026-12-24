package dir3

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

// Pagination and text bounds shared by the CLI and the MCP schemas.
const (
	DefaultLimit   = 50
	MaxLimit       = 500
	MaxOffset      = 200_000
	MinQueryLength = 2
	MaxQueryLength = 100
)

// Patterns shared with the MCP schemas.
const (
	NIFPattern  = `^[A-Za-z][0-9]{7}[0-9A-Za-z]$`
	TypePattern = `^[A-Z]{2}$`
)

// nifRe checks the kind of entity in the first letter. The last character can be any
// letter, because the workbooks publish some that are not standard, such as P3148400W.
var nifRe = regexp.MustCompile(`^[ABCDEFGHJNPQRSUVW][0-9]{7}[0-9A-Z]$`)

func validateText(field, s string) error {
	if safe.HasInvalidInput(s) {
		return &ValidationError{Message: field + " contains invalid UTF-8, control, or BiDi characters"}
	}
	if len([]rune(s)) > MaxQueryLength {
		return &ValidationError{Message: fmt.Sprintf("%s exceeds %d characters", field, MaxQueryLength)}
	}
	if foldSearch(s) == "" {
		return &ValidationError{Message: field + " must contain letters or digits"}
	}
	return nil
}

// parseQuery splits a free-text query into folded words.
func parseQuery(q string) ([]string, error) {
	if q == "" {
		return nil, nil
	}
	if err := validateText("query", q); err != nil {
		return nil, err
	}
	folded := foldSearch(q)
	if len([]rune(folded)) < MinQueryLength {
		return nil, &ValidationError{Message: fmt.Sprintf("query must have at least %d letters or digits", MinQueryLength)}
	}
	return strings.Fields(folded), nil
}

// parseNIF normalizes an entity tax number. Personal numbers (DNI and NIE) are rejected
// because DIR3 only publishes entities.
func parseNIF(raw string) (string, error) {
	if err := validateText("nif", raw); err != nil {
		return "", err
	}
	nif := strings.ToUpper(strings.NewReplacer(" ", "", "-", "", ".", "").Replace(raw))
	if !nifRe.MatchString(nif) {
		return "", &ValidationError{Message: "nif must be an entity tax number such as P2807900B (one letter, seven digits, and a control character)"}
	}
	return nif, nil
}

func validatePage(limit, offset int) error {
	if limit < 1 || limit > MaxLimit {
		return &ValidationError{Message: fmt.Sprintf("limit must be between 1 and %d", MaxLimit)}
	}
	if offset < 0 || offset > MaxOffset {
		return &ValidationError{Message: fmt.Sprintf("offset must be between 0 and %d", MaxOffset)}
	}
	return nil
}

// EntityTypes lists the published codes of public entity types.
var EntityTypes = func() []string {
	var out []string
	for code := range entityTypeNames {
		out = append(out, code)
	}
	slices.Sort(out)
	return out
}()

var latinFold = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ñ", "n", "ç", "c", "·", "",
)

// foldText lowercases, removes Latin diacritics (precomposed or combining), and
// collapses whitespace so that "Málaga" and "MALAGA" compare equal.
func foldText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 0x80 && unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
	return strings.Join(strings.Fields(latinFold.Replace(s)), " ")
}

// foldSearch also drops periods and turns other punctuation into spaces, so that
// "C.E.I.P. Goya" matches "ceip goya" and "L'Hospitalet" matches "l hospitalet".
func foldSearch(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '.' || r == '·':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r):
			return r
		}
		return ' '
	}, s)
	return foldText(s)
}
