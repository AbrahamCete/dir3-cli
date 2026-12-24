package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

type harness struct {
	app            *App
	srv            *dir3test.Server
	stdout, stderr bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{srv: dir3test.New(t)}
	h.app = &App{
		Version: "0.1.0",
		Client:  dir3.NewClient(dir3.WithBaseURL(h.srv.URL), dir3.WithRetryDelay(0)),
		Stdin:   strings.NewReader(""),
		Stdout:  &h.stdout,
		Stderr:  &h.stderr,
	}
	return h
}

func (h *harness) run(args ...string) int {
	h.stdout.Reset()
	h.stderr.Reset()
	return h.app.Run(context.Background(), args)
}

var dataCommands = [][]string{
	{"search", "madrid", "--scope", "eell"},
	{"get", "EA0008567"},
	{"get", "O00000672"},
	{"tree", "J00036207"},
	{"nif", "P2807900B", "--scope=eell"},
	{"offices", "--province", "a coruña"},
	{"offices", "--scope", "oficinas-eell", "--sir"},
	{"datasets", "--scope", "ugep"},
}

func TestDataCommandsJSONAndHuman(t *testing.T) {
	h := newHarness(t)
	for _, args := range dataCommands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if code := h.run(args...); code != ExitOK || h.stderr.Len() != 0 {
				t.Fatalf("exit=%d stderr=%s", code, h.stderr.String())
			}
			var out dir3.Meta
			if err := json.Unmarshal(h.stdout.Bytes(), &out); err != nil || out.Source.Attribution != dir3.AttributionText || out.Warnings == nil || out.DatasetDate == nil {
				t.Fatalf("output = %s, %v", h.stdout.String(), err)
			}
			if code := h.run(append(args, "--human")...); code != ExitOK {
				t.Fatalf("human exit=%d stderr=%s", code, h.stderr.String())
			}
			human := h.stdout.String()
			if !strings.Contains(human, "Source: "+dir3.AttributionText+" ("+dir3.LicenseURL+")") || !strings.Contains(human, "Dataset date: 2026-06-29") || !strings.Contains(human, "loopback override active") {
				t.Fatalf("missing footer or notice:\n%s", human)
			}
		})
	}
}

func TestMissingValuesAreNullOrLeftOut(t *testing.T) {
	h := newHarness(t)
	h.run("get", "LA9999999")
	if out := h.stdout.String(); !strings.Contains(out, `"nif": null`) || strings.Contains(out, `"province"`) {
		t.Errorf("JSON output = %s", out)
	}
	h.run("search", "entidades locales", "--scope", "eell", "--human")
	if out := h.stdout.String(); !strings.Contains(out, "NIF N/A") {
		t.Errorf("human output = %s", out)
	}
}

func TestUpstreamTextIsMadeSafe(t *testing.T) {
	h := newHarness(t)
	row := []string{"CC0000002", "a\u0085\u202eb", "1", "EA0008567", "Presidencia", "V"}
	h.srv.File("Listado Camaras de Comercio.xlsx").Body = dir3test.XLSX(dir3test.Data(dir3test.SimpleHeader, row))
	h.run("get", "CC0000002")
	if out := h.stdout.String(); strings.ContainsAny(out, "\u0085\u202e") || !strings.Contains(out, `\u202e`) {
		t.Errorf("JSON output = %q", out)
	}
	h.run("get", "CC0000002", "--human")
	if out := h.stdout.String(); strings.ContainsAny(out, "\u0085\u202e") || !strings.HasPrefix(out, "CC0000002  ab\n") {
		t.Errorf("human output = %q", out)
	}
}

func TestInvalidInputExitsTwoWithoutIO(t *testing.T) {
	h := newHarness(t)
	for name, args := range map[string][]string{
		"unknown command":      {"find"},
		"unknown flag":         {"get", "L01280796", "--all"},
		"missing code":         {"get"},
		"missing nif":          {"nif"},
		"search without text":  {"search"},
		"two texts":            {"search", "madrid", "centro"},
		"positional":           {"datasets", "age"},
		"positional after --":  {"datasets", "--", "age"},
		"empty positional":     {"get", ""},
		"BiDi positional":      {"search", "a\u202eb"},
		"repeated value flag":  {"offices", "--province", "03", "--province", "03"},
		"repeated alias":       {"offices", "--province", "03", "-province=03"},
		"repeated bool flag":   {"version", "--human", "--human=false"},
		"bad bool":             {"offices", "--sir=maybe"},
		"flag without value":   {"offices", "--province"},
		"flag eats flag":       {"offices", "--province", "--human"},
		"empty value":          {"offices", "--province", ""},
		"invisible value":      {"offices", "--province", "\u200b"},
		"control value":        {"offices", "--province", "a\x07b"},
		"invalid UTF-8":        {"offices", "--province", "a\xff"},
		"empty scope item":     {"search", "madrid", "--scope", "age,,eell"},
		"unknown scope":        {"search", "madrid", "--scope", "mars"},
		"zero limit":           {"offices", "--limit", "0"},
		"padded limit":         {"offices", "--limit", "010"},
		"overflowing limit":    {"offices", "--limit", "99999999999999999999"},
		"negative offset":      {"offices", "--offset=-1"},
		"limit on get":         {"get", "L01280796", "--limit", "5"},
		"zero timeout":         {"offices", "--timeout", "0s"},
		"bad timeout":          {"offices", "--timeout", "soon"},
		"bad code":             {"tree", "../x"},
		"mcp arguments":        {"mcp", "--human"},
		"help topic":           {"help", "find"},
		"help with two topics": {"help", "get", "tree"},
		"version argument":     {"version", "x"},
		"subcommand --help":    {"get", "--help"},
	} {
		if code := h.run(args...); code != ExitUsage || h.stdout.Len() != 0 || !strings.Contains(h.stderr.String(), "rror") {
			t.Errorf("%s: exit=%d stdout=%q stderr=%q", name, code, h.stdout.String(), h.stderr.String())
		}
	}
	if n := h.srv.Hits.Load(); n != 0 {
		t.Fatalf("invalid input made %d requests", n)
	}
}

func TestExitCodes(t *testing.T) {
	tests := []struct {
		name   string
		status int
		header string
		exit   int
		code   string
	}{
		{"missing page", 404, "", ExitUpstream, "upstream_error"},
		{"rate limited", 429, "3", ExitUpstream, "rate_limited"},
		{"blocked", 403, "", ExitUpstream, "rate_limited"},
		{"server error", 500, "", ExitUpstream, "upstream_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.srv.Before = func(w http.ResponseWriter, _ *http.Request) bool {
				if tt.header != "" {
					w.Header().Set("Retry-After", tt.header)
				}
				w.WriteHeader(tt.status)
				return true
			}
			if code := h.run("get", "L01280796"); code != tt.exit {
				t.Fatalf("exit = %d", code)
			}
			var env cliErrorEnvelope
			if err := json.Unmarshal(h.stderr.Bytes(), &env); err != nil || env.Error.Code != tt.code || env.Error.RetryAfter != tt.header {
				t.Fatalf("stderr = %s", h.stderr.String())
			}
			h.run("get", "L01280796", "--human")
			if !strings.HasPrefix(h.stderr.String(), "Error: ") {
				t.Fatalf("human stderr = %s", h.stderr.String())
			}
		})
	}
}

func TestUnknownCodeExitsThree(t *testing.T) {
	h := newHarness(t)
	for _, cmd := range []string{"get", "tree"} {
		if code := h.run(cmd, "L00000000"); code != ExitNotFound || h.stdout.Len() != 0 || !strings.Contains(h.stderr.String(), `"not_found"`) {
			t.Errorf("%s: exit=%d stderr=%s", cmd, code, h.stderr.String())
		}
	}
	if code := h.run("search", "zzzz", "--scope", "age"); code != ExitOK || !strings.Contains(h.stdout.String(), `"units": []`) {
		t.Errorf("empty search: exit=%d %s", code, h.stdout.String())
	}
}

func TestTimeoutFlag(t *testing.T) {
	h := newHarness(t)
	h.srv.Before = func(_ http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true }
	if code := h.run("datasets", "--timeout", "50ms"); code != ExitUpstream || !strings.Contains(h.stderr.String(), `"timeout"`) {
		t.Fatalf("exit=%d stderr=%s", code, h.stderr.String())
	}
}

func TestSecretsInArgumentsAreNotEchoed(t *testing.T) {
	h := newHarness(t)
	const secret = "Bear\u202eer secret123"
	for _, args := range [][]string{{secret}, {"help", secret}, {"get", "--" + secret}, {"get", "--" + secret + "=x"}, {"get", "Bearer secret123"}, {"offices", "--timeout", "Bearer secret123"}} {
		if code := h.run(args...); code != ExitUsage || strings.Contains(h.stderr.String(), "secret123") {
			t.Errorf("%q: exit=%d stderr=%s", args, code, h.stderr.String())
		}
	}
}

func TestHelpCoversEveryCommand(t *testing.T) {
	h := newHarness(t)
	if h.run() != ExitOK || h.run("--help") != ExitOK {
		t.Fatal("general help failed")
	}
	usage := h.stdout.String()
	for _, cmd := range []string{"search", "get", "tree", "nif", "offices", "datasets", "mcp", "version", "help"} {
		if !strings.Contains(usage, "\n  "+cmd) {
			t.Errorf("usage does not list %s", cmd)
		}
		if code := h.run("help", cmd); code != ExitOK || !strings.HasPrefix(h.stdout.String(), "Usage: dir3 "+cmd) {
			t.Errorf("help %s: exit=%d %s", cmd, code, h.stdout.String())
		}
	}
	if h.run("help", "tree"); !strings.Contains(h.stdout.String(), "search --parent <code>") {
		t.Errorf("help tree does not say where the other children are: %s", h.stdout.String())
	}
	if !strings.Contains(usage, dir3.LicenseURL) || !strings.Contains(usage, dir3.AttributionText) {
		t.Error("usage lacks the licence")
	}
}

func TestVersion(t *testing.T) {
	h := newHarness(t)
	h.run("version")
	var v map[string]string
	if err := json.Unmarshal(h.stdout.Bytes(), &v); err != nil || v["version"] != "0.1.0" || v["name"] != "dir3-cli" {
		t.Fatalf("version = %s", h.stdout.String())
	}
	if h.run("--version", "--human"); h.stdout.String() != "dir3-cli 0.1.0\n" {
		t.Fatalf("version = %q", h.stdout.String())
	}
}

func TestMCPWiring(t *testing.T) {
	h := newHarness(t)
	if code := h.run("mcp"); code != ExitUpstream {
		t.Fatalf("missing runner: exit=%d", code)
	}
	for _, tt := range []struct {
		err  error
		code int
	}{{nil, ExitOK}, {io.ErrClosedPipe, ExitUpstream}} {
		h.app.RunMCP = func(_ context.Context, c *dir3.Client, _ io.Reader, _ io.Writer) error {
			if c != h.app.Client {
				t.Error("wrong client")
			}
			return tt.err
		}
		if code := h.run("mcp"); code != tt.code {
			t.Errorf("runner error %v: exit=%d", tt.err, code)
		}
	}
}

func TestEffectiveHumanFlag(t *testing.T) {
	for args, want := range map[string]bool{"": false, "--human": true, "-human": true, "--human=false": false, "--human=1": true, "-- --human": false} {
		if got := EffectiveHumanFlag(strings.Fields(args)); got != want {
			t.Errorf("%q = %v", args, got)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestOutputFailureExitsOne(t *testing.T) {
	h := newHarness(t)
	h.app.Stdout = failingWriter{}
	for _, args := range append(dataCommands, []string{"version"}, []string{"help"}) {
		if code := h.run(args...); code != ExitUpstream || h.stderr.Len() == 0 {
			t.Errorf("%v: exit=%d", args, code)
		}
	}
}

func TestBlockedWritersRespectContext(t *testing.T) {
	r, w := io.Pipe() // nobody reads
	defer r.Close()
	h := newHarness(t)
	h.app.Stdout, h.app.Stderr = w, w
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	done := make(chan int, 1)
	go func() { done <- h.app.Run(ctx, []string{"help"}) }()
	select {
	case code := <-done:
		if code != ExitUpstream {
			t.Fatalf("exit = %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked output ignores cancellation")
	}
}
