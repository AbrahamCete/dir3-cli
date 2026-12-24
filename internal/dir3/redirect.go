package dir3

import (
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

func canonicalPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if equalFoldASCII(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// makeRedirectChecker enforces strict same-origin parity, rejects credentials/fragments,
// and verifies redirects preserve the escaped API path and canonical query parameters.
func makeRedirectChecker(baseRaw string) func(req *http.Request, via []*http.Request) error {
	baseU, _ := url.Parse(baseRaw)
	loopbackBase := baseU != nil && isLoopbackHost(baseU.Hostname())
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream exceeded redirect limit"}}
		}
		orig := baseU
		if orig == nil && len(via) > 0 {
			orig = via[0].URL
		}
		if orig == nil || req.URL == nil {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect target could not be verified"}}
		}
		if !equalFoldASCII(orig.Scheme, req.URL.Scheme) {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream attempted cross-scheme redirect (blocked)"}}
		}
		if !equalFoldASCII(orig.Hostname(), req.URL.Hostname()) || canonicalPort(orig) != canonicalPort(req.URL) {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream attempted cross-origin redirect (blocked)"}}
		}
		if req.URL.User != nil {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect contained credentials (blocked)"}}
		}
		if len(via) > 0 && via[0].Method != req.Method {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect changed the request method (blocked)"}}
		}
		if req.URL.Fragment != "" {
			return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect contained fragment (blocked)"}}
		}
		if len(via) > 0 && via[0].URL != nil {
			initURL := via[0].URL
			if req.Response != nil && !isRawLocationSafe(req.Response.Header.Get("Location")) {
				return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect contained ambiguous path or query syntax (blocked)"}}
			}
			if !sameApprovedRedirectPath(initURL, req.URL) {
				return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect altered approved API route (blocked)"}}
			}
			if !sameApprovedRedirectQuery(initURL, req.URL) {
				return &nonRetryableError{err: &UpstreamError{Message: "upstream redirect altered approved query parameters (blocked)"}}
			}
		}
		req.URL.Scheme = strings.ToLower(req.URL.Scheme)
		if loopbackBase {
			canonHost := canonicalLoopbackHost(req.URL.Hostname())
			if p := req.URL.Port(); p != "" {
				req.URL.Host = net.JoinHostPort(canonHost, p)
			} else if strings.Contains(canonHost, ":") {
				req.URL.Host = "[" + canonHost + "]"
			} else {
				req.URL.Host = canonHost
			}
		}
		return nil
	}
}

func isRawLocationSafe(rawLoc string) bool {
	if rawLoc == "" || strings.Contains(rawLoc, "#") {
		return false
	}
	pathPart := rawLoc
	queryPart := ""
	if qIdx := strings.IndexByte(rawLoc, '?'); qIdx >= 0 {
		pathPart = rawLoc[:qIdx]
		queryPart = rawLoc[qIdx+1:]
	}
	if strings.HasPrefix(pathPart, "//") {
		rest := pathPart[2:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathPart = rest[slash:]
		} else {
			pathPart = "/"
		}
	} else if schemeEnd := strings.Index(pathPart, "://"); schemeEnd > 0 {
		rest := pathPart[schemeEnd+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathPart = rest[slash:]
		} else {
			pathPart = "/"
		}
	}
	lowerPath := strings.ToLower(pathPart)
	if strings.Contains(lowerPath, "//") || strings.Contains(lowerPath, "\\") ||
		strings.Contains(lowerPath, "%2f") || strings.Contains(lowerPath, "%5c") || strings.Contains(lowerPath, "%2e") {
		return false
	}
	normPath := pathPart
	if len(normPath) > 1 && strings.HasSuffix(normPath, "/") {
		normPath = normPath[:len(normPath)-1]
	}
	for _, seg := range strings.Split(strings.TrimPrefix(normPath, "/"), "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	if queryPart != "" {
		if strings.Contains(queryPart, ";") {
			return false
		}
		if _, err := url.ParseQuery(queryPart); err != nil {
			return false
		}
	}
	return true
}

func sameApprovedRedirectPath(initURL, targetURL *url.URL) bool {
	rawPath := targetURL.RawPath
	if rawPath == "" {
		rawPath = targetURL.Path
	}
	if rawPath == "" {
		rawPath = "/"
	}
	lowerRaw := strings.ToLower(rawPath)
	if strings.Contains(lowerRaw, "//") || strings.Contains(lowerRaw, "\\") ||
		strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%2e") {
		return false
	}
	normTarget := rawPath
	if len(normTarget) > 1 && strings.HasSuffix(normTarget, "/") {
		normTarget = normTarget[:len(normTarget)-1]
	}
	if normTarget != "/" {
		for _, seg := range strings.Split(strings.TrimPrefix(normTarget, "/"), "/") {
			if seg == "" || seg == "." || seg == ".." {
				return false
			}
		}
	}
	initEsc := initURL.EscapedPath()
	if initEsc == "" {
		initEsc = "/"
	}
	if len(initEsc) > 1 && strings.HasSuffix(initEsc, "/") {
		initEsc = initEsc[:len(initEsc)-1]
	}
	return normTarget == initEsc
}

func sameApprovedRedirectQuery(initURL, targetURL *url.URL) bool {
	if targetURL.RawQuery == "" {
		return initURL.RawQuery == "" && !targetURL.ForceQuery && !initURL.ForceQuery
	}
	if strings.Contains(targetURL.RawQuery, ";") {
		return false
	}
	for _, part := range strings.Split(targetURL.RawQuery, "&") {
		if part == "" {
			return false
		}
	}
	reqQ, err := url.ParseQuery(targetURL.RawQuery)
	if err != nil {
		return false
	}
	initQ, err := url.ParseQuery(initURL.RawQuery)
	if err != nil {
		return false
	}
	if len(reqQ) != len(initQ) {
		return false
	}
	for k, iv := range initQ {
		rv, ok := reqQ[k]
		if !ok || len(rv) != len(iv) {
			return false
		}
		ivCopy := append([]string(nil), iv...)
		rvCopy := append([]string(nil), rv...)
		sort.Strings(ivCopy)
		sort.Strings(rvCopy)
		for i := range ivCopy {
			if ivCopy[i] != rvCopy[i] {
				return false
			}
		}
	}
	return true
}
