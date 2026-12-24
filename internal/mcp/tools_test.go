package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
)

func handshakeLines() []string {
	return []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
}

func callLine(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

// callTool returns the decoded tool payload and its isError flag.
func callTool(t *testing.T, c *dir3.Client, name, args string) (map[string]any, bool) {
	t.Helper()
	params := fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args)
	resp := handleToolCall(context.Background(), c, json.RawMessage(`1`), json.RawMessage(params), 0)
	res, ok := resp.Result.(toolCallResult)
	if !ok || len(res.Content) != 1 {
		t.Fatalf("%s %s: %+v", name, args, resp)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &out); err != nil {
		t.Fatal(err)
	}
	return out, res.IsError
}

func TestToolsReturnDataWithAttribution(t *testing.T) {
	m := newMock(t)
	tests := []struct {
		name, args, key string
		want            any
	}{
		{"dir3_search_units", `{"query":"ayuntamiento madrid","scope":["eell"],"type":"AY","province":"madrid"}`, "total_matched", 2.0},
		{"dir3_search_units", `{"nif":"p2807900b","scope":["eell","gal"]}`, "total_matched", 2.0},
		{"dir3_search_units", `{"nif":"P3148400W","scope":["eell"]}`, "total_matched", 0.0},
		{"dir3_search_units", `{"parent":"L01280730","scope":["ugep"]}`, "total_matched", 1.0},
		{"dir3_search_units", `{"query":"ayuntamiento","scope":["eell"],"limit":1}`, "next_offset", 1.0},
		{"dir3_get_unit", `{"code":"L01280796"}`, "dataset_date", "2026-06-29"},
		{"dir3_unit_tree", `{"code":"LA0000812","limit":5,"offset":0}`, "ancestors_complete", true},
		{"dir3_search_offices", `{"province":"A Coruña","community":"galicia"}`, "total_matched", 1.0},
		{"dir3_search_offices", `{"scope":"oficinas-eell","sir_only":true,"unit":"L01280796","query":"registro"}`, "total_matched", 1.0},
	}
	c := m.client()
	for _, tt := range tests {
		out, isErr := callTool(t, c, tt.name, tt.args)
		if isErr || out[tt.key] != tt.want {
			t.Errorf("%s %s: %s = %v, want %v", tt.name, tt.args, tt.key, out[tt.key], tt.want)
		}
		src, _ := out["source"].(map[string]any)
		if src["attribution"] != dir3.AttributionText || src["license"] != dir3.LicenseURL {
			t.Errorf("%s: source = %v", tt.name, src)
		}
		if _, ok := out["warnings"].([]any); !ok {
			t.Errorf("%s: warnings must always be an array: %v", tt.name, out["warnings"])
		}
	}
}

func TestTreeDescriptionPointsToOtherWorkbooks(t *testing.T) {
	for _, tool := range listTools() {
		if tool.Name == "dir3_unit_tree" && (!strings.Contains(tool.Description, "organic units only") || !strings.Contains(tool.Description, "dir3_search_units with parent")) {
			t.Errorf("description = %s", tool.Description)
		}
	}
}

func TestInvalidArgumentsAreRejectedBeforeIO(t *testing.T) {
	bad := []struct{ name, args string }{
		{"unknown_tool", `{}`},
		{"dir3_search_units", `{}`},
		{"dir3_search_units", `{"query":null}`},
		{"dir3_search_units", `{"query":""}`},
		{"dir3_search_units", `{"query":"\u200b"}`},
		{"dir3_search_units", `{"query":"a\u202eb"}`},
		{"dir3_search_units", `{"query":["madrid"]}`},
		{"dir3_search_units", `{"query":"madrid","scope":"eell"}`},
		{"dir3_search_units", `{"query":"madrid","scope":[]}`},
		{"dir3_search_units", `{"query":"madrid","scope":[1]}`},
		{"dir3_search_units", `{"query":"madrid","scope":["eell","eell"]}`},
		{"dir3_search_units", `{"query":"madrid","scope":["mars"]}`},
		{"dir3_search_units", `{"query":"madrid","limit":501}`},
		{"dir3_search_units", `{"query":"madrid","limit":1.0}`},
		{"dir3_search_units", `{"query":"madrid","limit":"5"}`},
		{"dir3_search_units", `{"query":"madrid","offset":-1}`},
		{"dir3_search_units", `{"query":"madrid","bogus":1}`},
		{"dir3_search_units", `{"query":"madrid","nif":"P2807900B"}`},
		{"dir3_search_units", `{"nif":"12345678Z"}`},
		{"dir3_get_unit", `{}`},
		{"dir3_get_unit", `{"code":"L0128"}`},
		{"dir3_get_unit", `{"code":"L01280796","limit":5}`},
		{"dir3_unit_tree", `{"code":"O00000318"}`},
		{"dir3_search_offices", `{"sir_only":"true"}`},
		{"dir3_search_offices", `{"province":"Narnia"}`},
		{"dir3_search_offices", `{"province":"Madrid","scope":"oficinas-age"}`},
	}
	m := newMock(t)
	for start := 0; start < len(bad); start += maxInflightToolCalls {
		batch := bad[start:min(start+maxInflightToolCalls, len(bad))]
		lines := handshakeLines()
		for i, b := range batch {
			lines = append(lines, callLine(100+i, b.name, b.args))
		}
		resps, err := runMCP(t, m, defaultServeOptions(), lines...)
		if err != nil {
			t.Fatalf("serveStdio: %v", err)
		}
		for i, b := range batch {
			if r := byID(resps, fmt.Sprint(100+i)); r == nil || r.Error == nil || r.Error.Code != -32602 {
				t.Errorf("%s %s: %+v", b.name, b.args, r)
			}
		}
	}
	if m.Hits.Load() != 0 {
		t.Fatalf("rejected arguments made %d requests", m.Hits.Load())
	}
}

func TestToolErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
	}{
		{"missing page", http.StatusNotFound, "upstream_error"},
		{"rate limit", http.StatusTooManyRequests, "rate_limited"},
		{"server error", http.StatusBadGateway, "upstream_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMock(t)
			m.Before = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(tt.status); return true }
			out, isErr := callTool(t, m.client(), "dir3_get_unit", `{"code":"L01280796"}`)
			body, _ := out["error"].(map[string]any)
			if !isErr || body["code"] != tt.code || strings.Contains(fmt.Sprint(body), "127.0.0.1") {
				t.Fatalf("result = %v", out)
			}
		})
	}
}

func TestUnknownCodeIsAToolError(t *testing.T) {
	out, isErr := callTool(t, newMock(t).client(), "dir3_get_unit", `{"code":"L00000000"}`)
	if body, _ := out["error"].(map[string]any); !isErr || body["code"] != "not_found" {
		t.Fatalf("result = %v", out)
	}
}

func TestSchemasAreClosedAndPatternsCompile(t *testing.T) {
	for _, tool := range listTools() {
		schema := tool.InputSchema
		if schema["additionalProperties"] != false || schema["type"] != "object" {
			t.Errorf("%s schema is open", tool.Name)
		}
		if _, ok := toolHandlers[tool.Name]; !ok {
			t.Errorf("%s has no handler", tool.Name)
		}
		for name, p := range schema["properties"].(props) {
			prop := p.(props)
			if prop["description"] == "" {
				t.Errorf("%s.%s has no description", tool.Name, name)
			}
			if pattern, ok := prop["pattern"].(string); ok {
				regexp.MustCompile(pattern)
			}
		}
	}
	if len(listTools()) != len(toolHandlers) {
		t.Error("tools and handlers differ")
	}
}

func TestInitializeRequiresEveryField(t *testing.T) {
	for _, params := range []string{
		`{"capabilities":{},"clientInfo":{"name":"a","version":"1"}}`,
		`{"protocolVersion":"2025-06-18","clientInfo":{"name":"a","version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":[],"clientInfo":{"name":"a","version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"version":"1"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"a"}}`,
		`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":" ","version":"1"}}`,
	} {
		resp, ok := handleInitialize(json.RawMessage(`1`), "v", json.RawMessage(params), true)
		if ok || resp.Error == nil || resp.Error.Code != -32602 {
			t.Errorf("%s accepted: %+v", params, resp)
		}
	}
}

func TestReservedEnvelopeKeyVariants(t *testing.T) {
	for _, key := range []string{"Result", "re\u017fult", "METHOD", "Error", "result"} {
		frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,%q:1}`, key)
		if _, code, err := validateAndExtractMCPFrame(context.Background(), []byte(frame)); err == nil || code != -32600 {
			t.Errorf("key %q: code %d, err %v", key, code, err)
		}
	}
	if _, _, err := validateAndExtractMCPFrame(context.Background(), []byte(`{"jsonrpc":"2.0","method":"ping","extra":1}`)); err != nil {
		t.Errorf("extension member rejected: %v", err)
	}
}

func TestOutboundFrameCapExcludesNewline(t *testing.T) {
	ping := `{"jsonrpc":"2.0","id":7,"method":"ping"}`
	want := `{"jsonrpc":"2.0","id":7,"result":{}}`
	for _, tt := range []struct {
		limit int
		fits  bool
	}{{len(want), true}, {len(want) - 1, false}} {
		opts := defaultServeOptions()
		opts.maxResponseBytes = tt.limit
		var out strings.Builder
		_ = serveStdio(context.Background(), newMock(t).client(), "v", strings.NewReader(ping+"\n"), &out, opts)
		if (out.String() == want+"\n") != tt.fits {
			t.Errorf("limit %d: output %q", tt.limit, out.String())
		}
	}
}

// slowWriter drains steadily but takes longer than one progress window per frame.
type slowWriter struct {
	delay time.Duration
	total int
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	w.total += len(p)
	return len(p), nil
}

func TestSteadySlowReaderIsNotCutOff(t *testing.T) {
	m := newMock(t)
	m.File(chambersFile).Body = chambers(32, "Camara "+strings.Repeat("A", 32<<10))
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 250 * time.Millisecond
	out := &slowWriter{delay: 20 * time.Millisecond}
	in := strings.Join(append(handshakeLines(), searchCall), "\n") + "\n"
	if err := serveStdio(context.Background(), m.client(), "v", strings.NewReader(in), out, opts); err != nil || out.total < 1<<20 {
		t.Fatalf("steady reader cut off after %d bytes: %v", out.total, err)
	}
}

func TestBlockedStdoutEndsTheServer(t *testing.T) {
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 50 * time.Millisecond
	r, w := io.Pipe() // nobody reads
	defer r.Close()
	done := make(chan error, 1)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	go func() { done <- serveStdio(context.Background(), newMock(t).client(), "v", in, w, opts) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked stdout reported success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server hangs on a blocked stdout")
	}
}

func TestEOFDrainCoversToolTimeout(t *testing.T) {
	if opts := defaultServeOptions(); opts.eofDrainTimeout <= opts.toolTimeout {
		t.Fatalf("EOF drain %v does not cover the tool timeout %v", opts.eofDrainTimeout, opts.toolTimeout)
	}
}
