package dir3

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

func TestValidateLoopbackBaseURL(t *testing.T) {
	good := map[string]string{
		"http://localhost:8080":     "http://localhost:8080",
		"http://LOCALHOST:8080/":    "http://localhost:8080",
		" http://127.0.0.1:1 ":      "http://127.0.0.1:1",
		"https://[::1]:443":         "https://[::1]:443",
		"http://[::ffff:127.0.0.1]": "http://127.0.0.1",
	}
	for in, want := range good {
		if got, err := ValidateLoopbackBaseURL(in); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "  ", "localhost:80", "ftp://localhost", "http://example.com", "http://localhost.example.com",
		"http://127.0.0.1.nip.io", "http://user:pw@localhost", "http://localhost/path", "http://localhost?x=1",
		"http://localhost#f", "http://localhost:", "http://localhost:0", "http://localhost:99999", "http://10.0.0.1",
		"http://0.0.0.0", "http://loc\u202ealhost", "http://\u212aocalhost", "https://administracionelectronica.gob.es",
	} {
		var bad *ValidationError
		if got, err := ValidateLoopbackBaseURL(in); !errors.As(err, &bad) {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestInvalidBaseURLOptionFailsClosed(t *testing.T) {
	var bad *ValidationError
	if err := indexErr(NewClient(WithBaseURL("http://example.com"))); !errors.As(err, &bad) {
		t.Fatalf("err = %v", err)
	}
}

func TestRequestShape(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || r.Header.Get("User-Agent") != UserAgent || r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("Cookie") != "" {
			t.Errorf("request = %s %v", r.Method, r.Header)
		}
		http.SetCookie(w, &http.Cookie{Name: "cookiesession1", Value: "x"})
		return false
	}
	if _, err := c.Get(context.Background(), "L01280796"); err != nil {
		t.Fatal(err)
	}
}

func TestLoopbackIgnoresProxyAndAcceptsMixedCaseLocalhost(t *testing.T) {
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	srv := dir3test.New(t)
	u, _ := url.Parse(srv.URL)
	c := NewClient(WithBaseURL("http://LOCALHOST:" + u.Port()))
	if tr := c.httpClient.Transport.(*http.Transport); tr.Proxy != nil {
		t.Error("loopback transport has a proxy")
	}
	if err := indexErr(c); err != nil || proxied.Load() != 0 {
		t.Fatalf("err = %v, proxied = %d", err, proxied.Load())
	}
}

// TestHTTP2ServersAreReadOverHTTP1 covers servers that prefer HTTP/2, like the PAE.
func TestHTTP2ServersAreReadOverHTTP1(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 1 {
			t.Errorf("protocol = %s", r.Proto)
		}
		_, _ = io.WriteString(w, dir3test.Index(dir3test.Files()))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	c := NewClient(WithBaseURL(srv.URL))
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	c.httpClient.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	if err := indexErr(c); err != nil {
		t.Fatal(err)
	}
}

func TestLoopbackDialerRefusesOtherHosts(t *testing.T) {
	dial := makeLoopbackDialContext(nil)
	for _, addr := range []string{"example.com:80", "10.0.0.1:80", "bad"} {
		if conn, err := dial(context.Background(), "tcp", addr); err == nil {
			conn.Close()
			t.Errorf("dialed %s", addr)
		}
	}
}

func TestStatusAndRetryPolicy(t *testing.T) {
	overflow := "99999999999999999999"
	tests := []struct {
		name       string
		status     int
		retryAfter []string
		hits       int32
		blocked    bool
	}{
		{"403", 403, nil, 1, true},
		{"429", 429, []string{"1"}, 1, true},
		{"400", 400, nil, 1, false},
		{"404", 404, nil, 1, false},
		{"500", 500, nil, 1, false},
		{"502", 502, nil, 1, false},
		{"504", 504, nil, 1, false},
		{"204", 204, nil, 1, false},
		{"503 without hint", 503, nil, 2, false},
		{"503 with zero", 503, []string{"0"}, 2, false},
		{"503 repeated equal", 503, []string{"0", "0"}, 2, false},
		{"503 past date", 503, []string{"Mon, 02 Jan 2006 15:04:05 GMT"}, 2, false},
		{"503 blank", 503, []string{""}, 1, false},
		{"503 conflicting", 503, []string{"0", "1"}, 1, false},
		{"503 too long", 503, []string{"6"}, 1, false},
		{"503 int64 overflow", 503, []string{overflow}, 1, false},
		{"503 duration overflow", 503, []string{"9223372036854775807"}, 1, false},
		{"503 negative", 503, []string{"-1"}, 1, false},
		{"503 fraction", 503, []string{"0.5"}, 1, false},
		{"503 far date", 503, []string{"Fri, 01 Jan 2100 00:00:00 GMT"}, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			srv.Before = func(w http.ResponseWriter, _ *http.Request) bool {
				for _, v := range tt.retryAfter {
					w.Header().Add("Retry-After", v)
				}
				w.WriteHeader(tt.status)
				return true
			}
			err := indexErr(c)
			var up *UpstreamError
			if !errors.As(err, &up) || up.StatusCode != tt.status || up.Blocked != tt.blocked {
				t.Fatalf("err = %#v", err)
			}
			if srv.Hits.Load() != tt.hits {
				t.Errorf("hits = %d, want %d", srv.Hits.Load(), tt.hits)
			}
		})
	}
}

func Test503ThenSuccess(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Before = func(w http.ResponseWriter, _ *http.Request) bool {
		if srv.Hits.Load() == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	}
	if _, err := c.Get(context.Background(), "L01280796"); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkFailuresAreNotRetried(t *testing.T) {
	quiet := log.New(io.Discard, "", 0)
	t.Run("dropped connection", func(t *testing.T) {
		c, srv := newTestClient(t)
		srv.Before = func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) }
		if err := indexErr(c); err == nil || srv.Hits.Load() != 1 {
			t.Fatalf("err = %v, hits = %d", err, srv.Hits.Load())
		}
	})
	t.Run("TLS", func(t *testing.T) {
		var conns atomic.Int32
		srv := httptest.NewUnstartedServer(http.NotFoundHandler())
		srv.Config.ErrorLog = quiet
		srv.StartTLS()
		defer srv.Close()
		c := NewClient(WithBaseURL(srv.URL))
		tr := c.httpClient.Transport.(*http.Transport)
		dial := tr.DialContext
		tr.DialContext = countingDial(dial, &conns)
		err := indexErr(c)
		if err == nil || !strings.Contains(err.Error(), "TLS") || conns.Load() != 1 {
			t.Fatalf("err = %v, connections = %d", err, conns.Load())
		}
	})
}

func TestRedirectGuard(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("cross-origin redirect was followed")
	}))
	defer other.Close()
	tests := []struct {
		name, location string
		ok             bool
	}{
		{"same path", dir3test.IndexPath, true},
		{"cross origin", other.URL + dir3test.IndexPath, false},
		{"other path", "/ctt/dir3", false},
		{"added query", dir3test.IndexPath + "?x=1", false},
		{"bare question mark", dir3test.IndexPath + "?", false},
		{"fragment", dir3test.IndexPath + "#x", false},
		{"encoded slash", strings.Replace(dir3test.IndexPath, "/descargas", "%2Fdescargas", 1), false},
		{"dot segments", "/x/.." + dir3test.IndexPath, false},
		{"credentials", "http://user:pw@{host}" + dir3test.IndexPath, false},
		{"other scheme", "https://{host}" + dir3test.IndexPath, false},
		{"malformed", "http://[::1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, srv := newTestClient(t)
			srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
				if srv.Hits.Load() > 1 {
					return false
				}
				w.Header().Set("Location", strings.Replace(tt.location, "{host}", r.Host, 1))
				w.WriteHeader(http.StatusFound)
				return true
			}
			err := indexErr(c)
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v", err)
			}
			if !tt.ok && srv.Hits.Load() != 1 {
				t.Errorf("hits = %d", srv.Hits.Load())
			}
		})
	}

	t.Run("workbook query must not change", func(t *testing.T) {
		c, srv := newTestClient(t)
		srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == dir3test.IndexPath {
				return false
			}
			w.Header().Set("Location", strings.Replace(r.URL.String(), "2744", "2741", 1))
			w.WriteHeader(http.StatusFound)
			return true
		}
		if _, err := c.Get(context.Background(), "L01280796"); err == nil || srv.Hits.Load() != 2 {
			t.Fatalf("err = %v, hits = %d", err, srv.Hits.Load())
		}
	})
	t.Run("loop", func(t *testing.T) {
		c, srv := newTestClient(t)
		srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Location", r.URL.String())
			w.WriteHeader(http.StatusFound)
			return true
		}
		if err := indexErr(c); err == nil || srv.Hits.Load() != maxRedirects+1 {
			t.Fatalf("err = %v, hits = %d", err, srv.Hits.Load())
		}
	})
}

func TestErrorsDoNotLeakURLs(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Close()
	if err := indexErr(c); err == nil || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("err = %v", err)
	}
}

func TestDeadlineAndCancellation(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Before = func(_ http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Datasets(ctx, DatasetsQuery{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel2)
	if _, err := c.Get(ctx2, "L01280796"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestCacheCoalescesConcurrentRequests(t *testing.T) {
	c, srv := newTestClient(t)
	release := make(chan struct{})
	srv.Before = func(http.ResponseWriter, *http.Request) bool { <-release; return false }
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := indexErr(c); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if srv.Hits.Load() != 1 {
		t.Fatalf("hits = %d", srv.Hits.Load())
	}
	for i, cached := range []bool{false, true} {
		res, err := c.Get(context.Background(), "L01280796")
		if err != nil || res.Source.Workbooks[0].Cached != cached || srv.Hits.Load() != 2 {
			t.Fatalf("read %d: %+v, %v after %d requests", i, res, err, srv.Hits.Load())
		}
	}
}

func TestCacheSkipsErrorsAndDamagedBodies(t *testing.T) {
	const name = "Listado Unidades EELL.xlsx"
	c, srv := newTestClient(t)
	file := srv.File(name)
	good := file.Body
	for what, body := range map[string][]byte{"block page": []byte("<html>blocked</html>"), "truncated": good[:len(good)/2], "empty": {}} {
		file.Body = body
		var up *UpstreamError
		if _, err := c.Get(context.Background(), "L01280796"); !errors.As(err, &up) {
			t.Fatalf("%s: err = %v", what, err)
		}
	}
	file.Body = good
	if _, err := c.Get(context.Background(), "L01280796"); err != nil || srv.Hits.Load() != 5 {
		t.Fatalf("err = %v, hits = %d", err, srv.Hits.Load())
	}
}

func TestMissingWorkbookRefreshesTheIndex(t *testing.T) {
	c, srv := newTestClient(t)
	if err := indexErr(c); err != nil {
		t.Fatal(err)
	}
	srv.File("Listado Unidades EELL.xlsx").ID = "9999" // the portal replaced the file
	var up *UpstreamError
	if _, err := c.Get(context.Background(), "L01280796"); !errors.As(err, &up) || up.StatusCode != 404 {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Get(context.Background(), "L01280796"); err != nil {
		t.Fatalf("the new link was not discovered: %v", err)
	}
}

func TestBodyRejectsEncodingAndSize(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Before = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Content-Encoding", "gzip")
		return false
	}
	if err := indexErr(c); err == nil || !strings.Contains(err.Error(), "content encoding") {
		t.Errorf("encoding: %v", err)
	}
	for _, chunked := range []bool{false, true} {
		c, srv = newTestClient(t)
		srv.File("Listado Unidades EELL.xlsx").Body = make([]byte, maxWorkbookBytes+1)
		srv.Before = func(w http.ResponseWriter, _ *http.Request) bool {
			if chunked {
				w.(http.Flusher).Flush()
			}
			return false
		}
		if _, err := c.Get(context.Background(), "L01280796"); err == nil || !strings.Contains(err.Error(), "size safety limit") {
			t.Errorf("chunked %v: %v", chunked, err)
		}
	}
}

func TestCacheWaitersSurviveACanceledOwner(t *testing.T) {
	c, srv := newTestClient(t)
	started := make(chan struct{})
	srv.Before = func(_ http.ResponseWriter, r *http.Request) bool {
		if srv.Hits.Load() == 1 {
			close(started)
			<-r.Context().Done()
			return true
		}
		return false
	}
	ownerCtx, cancelOwner := context.WithCancel(context.Background())
	owner, waiter := make(chan error, 1), make(chan error, 1)
	go func() { _, err := c.Datasets(ownerCtx, DatasetsQuery{}); owner <- err }()
	<-started
	go func() { waiter <- indexErr(c) }()
	time.Sleep(30 * time.Millisecond)
	cancelOwner()
	if err := <-owner; !errors.Is(err, context.Canceled) {
		t.Errorf("owner: %v", err)
	}
	if err := <-waiter; err != nil || srv.Hits.Load() != 2 {
		t.Errorf("waiter: %v after %d requests", err, srv.Hits.Load())
	}
}

func TestCacheExpiryAndLimits(t *testing.T) {
	now := time.Unix(0, 0)
	cache := newBodyCache(cacheTTL, 2, 10, func() time.Time { return now })
	loads := 0
	get := func(key string, size int) bool {
		_, cached, err := cache.get(context.Background(), key, func(context.Context) (payload, error) {
			loads++
			return payload{body: make([]byte, size)}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return cached
	}
	get("a", 4)
	now = now.Add(time.Minute)
	get("b", 4)
	now = now.Add(time.Minute)
	if !get("a", 4) {
		t.Error("a is not cached")
	}
	now = now.Add(time.Minute)
	get("c", 4) // evicts b, the least recently used
	if !get("a", 4) || get("b", 4) {
		t.Error("wrong entry evicted")
	}
	get("huge", 11)
	if get("huge", 11) || len(cache.entries) > 2 || cache.totalBytes > 10 {
		t.Errorf("limits broken: %d entries, %d bytes", len(cache.entries), cache.totalBytes)
	}
	now = now.Add(cacheTTL)
	if get("b", 4) {
		t.Error("expired entry served")
	}
}

func TestCacheOwnerPanicReleasesWaiters(t *testing.T) {
	cache := newBodyCache(cacheTTL, 2, 10, time.Now)
	func() {
		defer func() { _ = recover() }()
		_, _, _ = cache.get(context.Background(), "k", func(context.Context) (payload, error) { panic("boom") })
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, err := cache.get(ctx, "k", func(context.Context) (payload, error) { return payload{}, nil }); err != nil {
		t.Fatalf("key is still locked: %v", err)
	}
}
