package dir3

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

const maxLinks = 500

// link is one workbook found on the downloads page.
type link struct {
	scope     string // empty when this package does not read the workbook
	kind      string
	file      string
	elementID string
	target    string // escaped path and query, exactly as published
}

var (
	hrefRe     = regexp.MustCompile(`(?i)\bhref\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	resourceRe = regexp.MustCompile(`(?i)^/ctt/resources/Soluciones/[0-9]+/Descargas/[^/\\]+\.xlsx$`)
	digitsRe   = regexp.MustCompile(`^[0-9]{1,12}$`)
)

// parseDownloads extracts every workbook link of the downloads page. The element ids are
// read from the page each time because the portal assigns them.
func parseDownloads(page []byte, baseURL string) ([]link, error) {
	if !utf8.Valid(page) {
		return nil, &formatError{"the downloads page is not UTF-8"}
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, &formatError{"invalid base URL"}
	}
	var out []link
	seen := map[string]bool{}
	known := false
	for _, m := range hrefRe.FindAllSubmatch(page, -1) {
		l, ok := parseLink(html.UnescapeString(string(bytes.Join(m[1:], nil))), base)
		if !ok || seen[l.target] {
			continue
		}
		seen[l.target] = true
		if len(out) == maxLinks {
			return nil, &formatError{"the downloads page has too many links"}
		}
		known = known || l.scope != ""
		out = append(out, l)
	}
	if !known {
		return nil, &formatError{"the downloads page lists no DIR3 workbook"}
	}
	return out, nil
}

func parseLink(raw string, base *url.URL) (link, bool) {
	raw = strings.TrimSpace(raw)
	if safe.HasInvalidInput(raw) || strings.Contains(raw, "#") {
		return link{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return link{}, false
	}
	if u.Host != "" && (!equalFoldASCII(u.Hostname(), base.Hostname()) || u.Scheme != "" && !equalFoldASCII(u.Scheme, base.Scheme) || u.Port() != base.Port()) {
		return link{}, false
	}
	if !resourceRe.MatchString(u.Path) || !isRawLocationSafe(raw) {
		return link{}, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 2 || len(q["idElemento"]) != 1 || len(q["idIniciativa"]) != 1 {
		return link{}, false
	}
	id := q.Get("idElemento")
	if !digitsRe.MatchString(id) || !digitsRe.MatchString(q.Get("idIniciativa")) {
		return link{}, false
	}
	file := u.Path[strings.LastIndexByte(u.Path, '/')+1:]
	scope, kind := classifyFile(file)
	return link{scope: scope, kind: kind, file: file, elementID: id, target: u.EscapedPath() + "?" + u.RawQuery}, true
}

// classifyFile maps a file name to a scope by its words, because the portal mixes
// spaces, hyphens, capitals, and typing errors ("Institucionles") between files.
func classifyFile(file string) (scope, kind string) {
	words := strings.FieldsFunc(foldText(file), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	has := func(prefix string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, prefix) })
	}
	switch {
	case len(words) == 0:
		return "", KindOther
	case strings.HasPrefix(words[0], "catalogo"):
		return "", KindCatalog
	case has("provision"):
		return "", KindTemplate
	case !strings.HasPrefix(words[0], "listado"):
		return "", KindOther
	}
	admin := ""
	switch {
	case slices.Contains(words, "age"):
		admin = "age"
	case slices.Contains(words, "ccaa"):
		admin = "ccaa"
	case slices.Contains(words, "eell"):
		admin = "eell"
	case has("universidad"):
		admin = "universidades"
	case has("justicia"):
		admin = "justicia"
	case has("instituci"):
		admin = "instituciones"
	}
	switch {
	case has("oficina") && slices.Contains(words, "sir"):
		scope = ScopeSIR
	case has("oficina"):
		scope = "oficinas-" + admin
	case has("ugep"):
		scope = "ugep-" + admin
	case has("unidad"):
		scope = admin
	case has("camara"):
		scope = "camaras"
	case has("grupo") && has("accion"):
		scope = "gal"
	}
	if kind = kindOf(scope); kind == "" {
		return "", KindOther
	}
	return scope, kind
}

// links returns the current workbook links.
func (c *Client) links(ctx context.Context) ([]link, error) {
	const label = "the DIR3 downloads page"
	p, _, err := c.fetch(ctx, downloadsPath, label, maxPageBytes, func(body []byte) error {
		_, err := parseDownloads(body, c.baseURL)
		return err
	})
	if err != nil {
		return nil, err
	}
	links, err := parseDownloads(p.body, c.baseURL)
	if err != nil {
		return nil, readError(ctx, err, label)
	}
	return links, nil
}

// findLink returns the first link of a scope and whether the page lists more than one.
func findLink(links []link, scope string) (l link, repeated bool, err error) {
	n := 0
	for _, x := range links {
		if x.scope == scope {
			if n == 0 {
				l = x
			}
			n++
		}
	}
	if n == 0 {
		return link{}, false, &UpstreamError{Message: fmt.Sprintf("the DIR3 downloads page no longer lists a workbook for scope %s", scope)}
	}
	return l, n > 1, nil
}
