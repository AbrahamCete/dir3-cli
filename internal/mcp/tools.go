package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
	"github.com/AbrahamCete/dir3-cli/internal/jsonx"
	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

func parseObjectNoDuplicateKeys(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		if _, exists := fields[key]; exists {
			return nil, errors.New("duplicate key")
		}
		if len(fields) >= maxMCPObjectKeys {
			return nil, errors.New("object key limit exceeded")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		fields[key] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("unterminated JSON object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing tokens")
	}
	return fields, nil
}

func validateMetaObject(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("_meta must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	if v, ok := fields["progressToken"]; ok && !isValidProgressToken(v) {
		return errors.New("_meta.progressToken must be a string or integer")
	}
	return nil
}

func isValidProgressToken(raw json.RawMessage) bool {
	tv := trimJSONWhitespace(raw)
	if len(tv) == 0 {
		return false
	}
	if tv[0] == '"' {
		if jsonx.HasUnpairedSurrogateEscape(tv) {
			return false
		}
		var s string
		return json.Unmarshal(tv, &s) == nil
	}
	if (tv[0] >= '0' && tv[0] <= '9') || tv[0] == '-' {
		_, err := jsonx.ParseExactJSONInt64(tv)
		return err == nil
	}
	return false
}

func validateEmptyObjectParams(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("params must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	for k, v := range fields {
		if k != "_meta" {
			return errors.New("unexpected parameter")
		}
		if err := validateMetaObject(v); err != nil {
			return err
		}
	}
	return nil
}

func validateToolsListParams(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("params must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	for k, v := range fields {
		switch k {
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return err
			}
		case "cursor":
			s, err := decodeString(v, "cursor")
			if err != nil {
				return errors.New("cursor must be a string")
			}
			if s != "" {
				return errors.New("invalid cursor: tools/list does not support pagination")
			}
		default:
			return errors.New("unexpected parameter")
		}
	}
	return nil
}

func validateClientCapabilities(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("capabilities must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	if rawRoots, ok := fields["roots"]; ok {
		tr := trimJSONWhitespace(rawRoots)
		if len(tr) == 0 || tr[0] != '{' {
			return errors.New("capabilities.roots must be a JSON object")
		}
		rootsFields, err := parseObjectNoDuplicateKeys(tr)
		if err != nil {
			return fmt.Errorf("capabilities.roots: %w", err)
		}
		if rawLC, okLC := rootsFields["listChanged"]; okLC {
			tlc := trimJSONWhitespace(rawLC)
			if !bytes.Equal(tlc, []byte("true")) && !bytes.Equal(tlc, []byte("false")) {
				return errors.New("capabilities.roots.listChanged must be a boolean")
			}
		}
	}
	for _, key := range []string{"sampling", "elicitation", "experimental"} {
		if rawVal, ok := fields[key]; ok {
			tv := trimJSONWhitespace(rawVal)
			if len(tv) == 0 || tv[0] != '{' {
				return fmt.Errorf("capabilities.%s must be a JSON object", key)
			}
		}
	}
	return nil
}

func handleInitialize(id json.RawMessage, version string, rawParams json.RawMessage, hasParams bool) (rpcResponse, bool) {
	if !hasParams {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: params object is required"}}, false
	}
	trimmed := trimJSONWhitespace(rawParams)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: expected JSON object"}}, false
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
	}
	if rawMeta, ok := fields["_meta"]; ok {
		if err := validateMetaObject(rawMeta); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
		}
	}
	rawProto, okProto := fields["protocolVersion"]
	if !okProto {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: protocolVersion must be a non-empty string"}}, false
	}
	protoReq, err := decodeString(rawProto, "protocolVersion")
	if err != nil || strings.TrimSpace(protoReq) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: protocolVersion must be a non-empty string"}}, false
	}
	rawCaps, okCaps := fields["capabilities"]
	if !okCaps {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: capabilities must be a JSON object"}}, false
	}
	if err := validateClientCapabilities(rawCaps); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
	}
	rawClient, okClient := fields["clientInfo"]
	trimmedClient := trimJSONWhitespace(rawClient)
	if !okClient || len(trimmedClient) == 0 || trimmedClient[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo must be a JSON object"}}, false
	}
	clientFields, err := parseObjectNoDuplicateKeys(trimmedClient)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo: " + err.Error()}}, false
	}
	rn, okN := clientFields["name"]
	if !okN {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.name must be a non-empty string"}}, false
	}
	clientName, err := decodeString(rn, "clientInfo.name")
	if err != nil || strings.TrimSpace(clientName) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.name must be a non-empty string"}}, false
	}
	rv, okV := clientFields["version"]
	if !okV {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.version must be a non-empty string"}}, false
	}
	clientVer, err := decodeString(rv, "clientInfo.version")
	if err != nil || strings.TrimSpace(clientVer) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.version must be a non-empty string"}}, false
	}
	proto := defaultProtocolVersion
	if supportedProtocolVersions[protoReq] {
		proto = protoReq
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"protocolVersion": proto,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "dir3-cli", "version": version},
		},
	}, true
}

type props = map[string]any

func objectSchema(required []string, properties props) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             required,
		"properties":           properties,
	}
}

func stringProp(pattern, description string) props {
	return props{"type": "string", "pattern": pattern, "description": description}
}

func enumProp(values []string, description string) props {
	return props{"type": "string", "enum": values, "description": description}
}

// withPaging adds the shared limit and offset arguments.
func withPaging(p props) props {
	p["limit"] = props{"type": "integer", "minimum": 1, "maximum": dir3.MaxLimit, "description": fmt.Sprintf("Rows per page (default %d).", dir3.DefaultLimit)}
	p["offset"] = props{"type": "integer", "minimum": 0, "maximum": dir3.MaxOffset, "description": "Matching rows to skip (default 0). Pass next_offset from the previous page."}
	return p
}

func listTools() []toolDefinition {
	ro := toolAnnotations{ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true}
	const caveats = " Check dataset_date and warnings: the workbooks are snapshots that can be months old."
	return []toolDefinition{
		{
			Name: "dir3_search_units",
			Description: "Search DIR3, Spain's official directory of public administration units: ministries, regions, town councils, universities, courts, and institutions. " +
				"Give query, nif, or parent. Results carry the DIR3 code, tax number, parent unit, and status. Use scope ugep with parent to list the FACe invoicing units of a body." + caveats,
			InputSchema: objectSchema([]string{}, withPaging(props{
				"query":    textProp("Words of the unit name, in Spanish or a co-official language. All must match; case and accents are ignored."),
				"nif":      stringProp(dir3.NIFPattern, "Entity tax number, such as P2807900B. Use it alone or with scope."),
				"scope":    props{"type": "array", "items": props{"type": "string", "enum": dir3.SearchScopes}, "minItems": 1, "maxItems": len(dir3.SearchScopes), "uniqueItems": true, "description": "Workbooks to read: age (state), ccaa (regions), eell (local), universidades, justicia, instituciones, camaras (chambers of commerce), gal (local action groups), or ugep and ugep-* (invoicing units). Default: all except ugep. Choose one when you can: it is much faster."},
				"parent":   stringProp(dir3.CodePattern, "Code of the unit on which the results depend directly."),
				"province": textProp("Province name or INE code. Only for scope eell, which becomes the default. Local units whose province is blank in the workbook, such as the comarcas, are left out and counted in a units_without_province warning."),
				"type":     enumProp(dir3.EntityTypes, "Public entity type, such as AY (town council), DP (provincial council), MN (ministry), or UN (university)."),
			})),
			Annotations: ro,
		},
		{
			Name:        "dir3_get_unit",
			Description: "Get one DIR3 record by its code: a unit (E, EA, A, L, LA, U, J, I), chamber (CC), local action group (GA), invoicing unit (GE), or registry office (O). Returns a not_found tool error when no published workbook contains the code." + caveats,
			InputSchema: objectSchema([]string{"code"}, props{
				"code": stringProp(dir3.CodePattern, "DIR3 code of nine characters, such as L01280796."),
			}),
			Annotations: ro,
		},
		{
			Name:        "dir3_unit_tree",
			Description: "Show where a DIR3 unit sits: its ancestors, root first, and one page of its direct children. Children are organic units only: to find chambers of commerce, local action groups, or (with scope ugep) invoicing units that depend on it, use dir3_search_units with parent. ancestors_complete is false when the published chain is broken." + caveats,
			InputSchema: objectSchema([]string{"code"}, withPaging(props{
				"code": stringProp(dir3.CodePattern, "Code of a unit, chamber, group, or invoicing unit; not of an office."),
			})),
			Annotations: ro,
		},
		{
			Name:        "dir3_search_offices",
			Description: "Search Spanish registry offices. The default list, oficinas-sir, has the offices connected to the registry interchange system (SIR) with their province and served units. The other lists have office type and services. No list publishes addresses or telephone numbers." + caveats,
			InputSchema: objectSchema([]string{}, withPaging(props{
				"query":     textProp("Words of the office name. All must match; case and accents are ignored."),
				"scope":     enumProp(dir3.OfficeScopes, "Office list (default oficinas-sir)."),
				"province":  textProp("Province name in any usual spelling, or INE code. Only for oficinas-sir."),
				"community": textProp("Autonomous community name or INE code. Only for oficinas-sir."),
				"unit":      stringProp(dir3.CodePattern, "Only offices that serve or belong to this unit code."),
				"sir_only":  props{"type": "boolean", "description": "Only offices connected to SIR (default false)."},
			})),
			Annotations: ro,
		},
	}
}

func textProp(description string) props {
	return props{"type": "string", "minLength": 1, "maxLength": dir3.MaxQueryLength, "description": description}
}

func parseStrictArgs(raw json.RawMessage, allowed map[string]bool) (map[string]json.RawMessage, error) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	if trimmed[0] != '{' {
		return nil, errors.New("arguments must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return nil, err
	}
	for k, v := range fields {
		if !allowed[k] {
			return nil, errors.New("unknown argument")
		}
		if bytes.Equal(trimJSONWhitespace(v), []byte("null")) {
			return nil, fmt.Errorf("argument %q must not be null", k)
		}
	}
	return fields, nil
}

func decodeString(raw json.RawMessage, name string) (string, error) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("argument %q must be a string", name)
	}
	if jsonx.HasUnpairedSurrogateEscape(trimmed) {
		return "", fmt.Errorf("argument %q contains an unpaired UTF-16 surrogate escape", name)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("argument %q must be a string", name)
	}
	return s, nil
}

func decodeIntegral(raw json.RawMessage, name string, minVal, maxVal int) (int, error) {
	trimmed := trimJSONWhitespace(raw)
	n, err := jsonx.ParseExactJSONInt64(trimmed)
	if err != nil {
		return 0, fmt.Errorf("argument %q must be an integer", name)
	}
	if n < int64(minVal) || n > int64(maxVal) {
		return 0, fmt.Errorf("argument %q must be an integer between %d and %d", name, minVal, maxVal)
	}
	return int(n), nil
}

func invalidParamsError(id json.RawMessage, msg string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: boundErrorMessage("invalid arguments: " + msg)}}
}

type boundedRawBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedRawBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errFrameTooLarge
	}
	return b.buf.Write(p)
}

// responseTooLarge is the short tool error that replaces an oversized result.
func responseTooLarge(id json.RawMessage, maxBytes int) rpcResponse {
	text := fmt.Sprintf(`{"error":{"code":"response_too_large","message":"response exceeded %d-byte output limit; retry with a smaller limit or a narrower filter"}}`, maxBytes)
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: toolCallResult{Content: []toolContent{{Type: "text", Text: text}}, IsError: true}}
}

// toolJSONResponse encodes tool results as compact JSON inside content[0].text with bounded
// intermediate buffering so oversized payloads abort immediately at maxResponseBytes.
func toolJSONResponse(id json.RawMessage, payload any, isError bool, maxBytes int) rpcResponse {
	if maxBytes <= 0 {
		maxBytes = maxResponseFrameBytes
	}
	bb := &boundedRawBuffer{limit: maxBytes}
	enc := json.NewEncoder(bb)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		if errors.Is(err, errFrameTooLarge) {
			return responseTooLarge(id, maxBytes)
		}
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32603, Message: "failed to encode tool response"}}
	}
	text := strings.TrimSuffix(bb.buf.String(), "\n")
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: toolCallResult{
			Content: []toolContent{{Type: "text", Text: text}},
			IsError: isError,
		},
	}
}

func mapDomainError(id json.RawMessage, err error, maxBytes int) rpcResponse {
	var valErr *dir3.ValidationError
	if errors.As(err, &valErr) {
		return invalidParamsError(id, valErr.Message)
	}
	var nfErr *dir3.NotFoundError
	if errors.As(err, &nfErr) {
		return toolJSONResponse(id, map[string]any{
			"error": map[string]any{
				"code":    "not_found",
				"message": safe.BoundRedacted(nfErr.Message, 512),
			},
		}, true, maxBytes)
	}
	var upErr *dir3.UpstreamError
	if errors.As(err, &upErr) {
		code := "upstream_error"
		if upErr.Blocked {
			code = "rate_limited"
		}
		errObj := map[string]any{
			"code":    code,
			"message": safe.BoundRedacted(upErr.Message, 512),
		}
		if upErr.StatusCode > 0 {
			errObj["status_code"] = upErr.StatusCode
		}
		if upErr.RetryAfter != "" {
			errObj["retry_after"] = safe.BoundRedacted(upErr.RetryAfter, 64)
		}
		return toolJSONResponse(id, map[string]any{"error": errObj}, true, maxBytes)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return toolJSONResponse(id, map[string]any{
			"error": map[string]any{
				"code":    "timeout",
				"message": "request timed out",
			},
		}, true, maxBytes)
	}
	return toolJSONResponse(id, map[string]any{
		"error": map[string]any{
			"code":    "internal_error",
			"message": safe.BoundRedacted(err.Error(), 512),
		},
	}, true, maxBytes)
}

func handleToolCall(ctx context.Context, client *dir3.Client, id json.RawMessage, rawParams json.RawMessage, maxBytes int) rpcResponse {
	trimmed := trimJSONWhitespace(rawParams)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: expected JSON object"}}
	}
	topFields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()}}
	}
	var (
		name    string
		rawArgs json.RawMessage
		hasName bool
		hasArgs bool
	)
	for k, v := range topFields {
		switch k {
		case "name":
			s, err := decodeString(v, "name")
			if err != nil || strings.TrimSpace(s) == "" || !utf8.ValidString(s) {
				return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: name must be a non-empty string"}}
			}
			name, hasName = s, true
		case "arguments":
			rawArgs, hasArgs = v, true
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()}}
			}
		default:
			return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: unexpected parameter"}}
		}
	}
	if !hasName {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: name is required"}}
	}
	if !hasArgs {
		rawArgs = json.RawMessage(`{}`)
	}
	if trimmedArgs := trimJSONWhitespace(rawArgs); len(trimmedArgs) == 0 || trimmedArgs[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: arguments must be a JSON object"}}
	}
	call, ok := toolHandlers[name]
	if !ok {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: unknown tool"}}
	}
	res, err := call(ctx, client, rawArgs)
	if err != nil {
		return mapDomainError(id, err, maxBytes)
	}
	return toolJSONResponse(id, res, false, maxBytes)
}

// toolHandlers decode their arguments strictly and then query the client, which validates
// values before any network I/O.
var toolHandlers = map[string]func(context.Context, *dir3.Client, json.RawMessage) (any, error){
	"dir3_search_units": func(ctx context.Context, c *dir3.Client, raw json.RawMessage) (any, error) {
		var q dir3.SearchQuery
		var nif string
		err := decodeArgs(raw, argTargets{
			texts:  map[string]*string{"query": &q.Query, "nif": &nif, "parent": &q.Parent, "province": &q.Province, "type": &q.Type},
			lists:  map[string]*[]string{"scope": &q.Scopes},
			limit:  &q.Limit,
			offset: &q.Offset,
		})
		if err != nil {
			return nil, err
		}
		if nif == "" {
			return c.Search(ctx, q)
		}
		if q.Query != "" || q.Parent != "" || q.Province != "" || q.Type != "" {
			return nil, &dir3.ValidationError{Message: "nif can only be combined with scope, limit, and offset"}
		}
		return c.NIF(ctx, dir3.NIFQuery{NIF: nif, Scopes: q.Scopes, Limit: q.Limit, Offset: q.Offset})
	},
	"dir3_get_unit": func(ctx context.Context, c *dir3.Client, raw json.RawMessage) (any, error) {
		var code string
		if err := decodeArgs(raw, argTargets{texts: map[string]*string{"code": &code}}); err != nil {
			return nil, err
		}
		return c.Get(ctx, code)
	},
	"dir3_unit_tree": func(ctx context.Context, c *dir3.Client, raw json.RawMessage) (any, error) {
		var q dir3.TreeQuery
		if err := decodeArgs(raw, argTargets{texts: map[string]*string{"code": &q.Code}, limit: &q.Limit, offset: &q.Offset}); err != nil {
			return nil, err
		}
		return c.Tree(ctx, q)
	},
	"dir3_search_offices": func(ctx context.Context, c *dir3.Client, raw json.RawMessage) (any, error) {
		var q dir3.OfficesQuery
		err := decodeArgs(raw, argTargets{
			texts:  map[string]*string{"query": &q.Query, "scope": &q.Scope, "province": &q.Province, "community": &q.Community, "unit": &q.Unit},
			flags:  map[string]*bool{"sir_only": &q.SIROnly},
			limit:  &q.Limit,
			offset: &q.Offset,
		})
		if err != nil {
			return nil, err
		}
		return c.Offices(ctx, q)
	},
}

// argTargets names the arguments of a tool and where to store them. A nil limit means
// that the tool has no paging.
type argTargets struct {
	texts         map[string]*string
	lists         map[string]*[]string
	flags         map[string]*bool
	limit, offset *int
}

func decodeVisibleText(raw json.RawMessage, name string) (string, error) {
	s, err := decodeString(raw, name)
	if err != nil {
		return "", err
	}
	if safe.HasInvalidInput(s) || safe.IsEffectivelyEmpty(s) {
		return "", fmt.Errorf("argument %q must be visible text without control or BiDi characters", name)
	}
	return s, nil
}

func decodeTextList(raw json.RawMessage, name string) ([]string, error) {
	var items []json.RawMessage
	if t := trimJSONWhitespace(raw); len(t) == 0 || t[0] != '[' || json.Unmarshal(t, &items) != nil {
		return nil, fmt.Errorf("argument %q must be an array of strings", name)
	}
	if len(items) == 0 || len(items) > len(dir3.SearchScopes) {
		return nil, fmt.Errorf("argument %q must have between 1 and %d items", name, len(dir3.SearchScopes))
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, err := decodeVisibleText(item, name)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out[:i], s) {
			return nil, fmt.Errorf("argument %q repeats an item", name)
		}
		out[i] = s
	}
	return out, nil
}

// decodeArgs fills the targets. It rejects unknown, null, empty, and wrongly typed values.
func decodeArgs(raw json.RawMessage, t argTargets) error {
	allowed := map[string]bool{"limit": t.limit != nil, "offset": t.offset != nil}
	for name := range t.texts {
		allowed[name] = true
	}
	for name := range t.lists {
		allowed[name] = true
	}
	for name := range t.flags {
		allowed[name] = true
	}
	args, err := parseStrictArgs(raw, allowed)
	if err != nil {
		return &dir3.ValidationError{Message: err.Error()}
	}
	if t.limit != nil {
		*t.limit = dir3.DefaultLimit
	}
	for name, v := range args {
		switch {
		case t.texts[name] != nil:
			*t.texts[name], err = decodeVisibleText(v, name)
		case t.lists[name] != nil:
			*t.lists[name], err = decodeTextList(v, name)
		case t.flags[name] != nil:
			switch string(trimJSONWhitespace(v)) {
			case "true":
				*t.flags[name] = true
			case "false":
			default:
				err = fmt.Errorf("argument %q must be a boolean", name)
			}
		case name == "limit":
			*t.limit, err = decodeIntegral(v, name, 1, dir3.MaxLimit)
		case name == "offset":
			*t.offset, err = decodeIntegral(v, name, 0, dir3.MaxOffset)
		}
		if err != nil {
			return &dir3.ValidationError{Message: err.Error()}
		}
	}
	return nil
}

func parseCancelledNotificationParams(raw json.RawMessage) (string, bool) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return "", false
	}
	var reqIDRaw json.RawMessage
	var hasReqID bool
	for k, v := range fields {
		switch k {
		case "requestId":
			reqIDRaw = v
			hasReqID = true
		case "reason":
			if _, err := decodeString(v, "reason"); err != nil {
				return "", false
			}
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return "", false
			}
		default:
			return "", false
		}
	}
	if !hasReqID {
		return "", false
	}
	return canonicalRequestID(reqIDRaw)
}
