// Package cli implements the dir3 command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

// App encapsulates CLI dependencies for testable execution.
type App struct {
	Version string
	Client  *dir3.Client
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	RunMCP  func(ctx context.Context, client *dir3.Client, in io.Reader, out io.Writer) error
}

// Run executes the CLI command and returns a stable exit code (0/1/2/3).
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return a.writeText(ctx, false, usageText)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "--help":
		if len(rest) > 0 {
			return a.usageError(ctx, EffectiveHumanFlag(rest), "unexpected argument for "+cmd)
		}
		return a.writeText(ctx, false, usageText)
	case "help":
		return a.runHelp(ctx, rest)
	case "version", "--version":
		return a.runVersion(ctx, rest)
	case "mcp":
		return a.runMCP(ctx, rest)
	case "search":
		return a.runSearch(ctx, rest)
	case "get":
		return a.runGet(ctx, rest)
	case "tree":
		return a.runTree(ctx, rest)
	case "nif":
		return a.runNIF(ctx, rest)
	case "offices":
		return a.runOffices(ctx, rest)
	case "datasets":
		return a.runDatasets(ctx, rest)
	}
	return a.usageError(ctx, EffectiveHumanFlag(args), fmt.Sprintf("unknown command %s (run 'dir3 help' for usage)", safe.QuoteInput(cmd)))
}

func (a *App) usageError(ctx context.Context, human bool, msg string) int {
	return writeError(ctx, a.Stderr, human, &dir3.ValidationError{Message: msg})
}

func (a *App) writeText(ctx context.Context, human bool, text string) int {
	if err := writeBytesContext(ctx, a.Stdout, []byte(text)); err != nil {
		return writeError(ctx, a.Stderr, human, err)
	}
	return ExitOK
}

func (a *App) runHelp(ctx context.Context, args []string) int {
	switch {
	case len(args) == 0:
		return a.writeText(ctx, false, usageText)
	case len(args) > 1:
		return a.usageError(ctx, EffectiveHumanFlag(args), "help accepts at most one command name")
	}
	text, ok := commandHelp[args[0]]
	if !ok {
		return a.usageError(ctx, EffectiveHumanFlag(args), "unknown help topic "+safe.QuoteInput(args[0]))
	}
	return a.writeText(ctx, false, text)
}

func (a *App) runVersion(ctx context.Context, args []string) int {
	c := newCommand("version", args)
	if err := c.parse(args); err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	if c.human {
		return a.writeText(ctx, true, "dir3-cli "+safe.SanitizeText(a.Version)+"\n")
	}
	if err := writeJSON(ctx, a.Stdout, map[string]string{"name": "dir3-cli", "version": a.Version}); err != nil {
		return writeError(ctx, a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runMCP(ctx context.Context, args []string) int {
	if len(args) > 0 {
		return a.usageError(ctx, EffectiveHumanFlag(args), "mcp does not accept arguments")
	}
	if a.RunMCP == nil {
		return writeError(ctx, a.Stderr, false, errors.New("MCP server runner is not configured"))
	}
	if err := a.RunMCP(ctx, a.Client, a.Stdin, a.Stdout); err != nil {
		return writeError(ctx, a.Stderr, false, err)
	}
	return ExitOK
}

// command declares the flags of one subcommand once and parses them strictly.
type command struct {
	fs        *flag.FlagSet
	boolFlags map[string]bool
	valFlags  map[string]bool
	human     bool
	timeout   time.Duration
	limitRaw  string
	offsetRaw string
	limit     int
	offset    int
	argName   string // positional argument, when the command has one
	argNeeded bool
	arg       string
}

// newCommand registers --human. The flag starts at its effective value so that parse
// errors already use the requested output mode.
func newCommand(name string, args []string) *command {
	c := &command{fs: flag.NewFlagSet(name, flag.ContinueOnError), boolFlags: map[string]bool{}, valFlags: map[string]bool{}}
	c.fs.SetOutput(io.Discard)
	c.fs.BoolVar(&c.human, "human", EffectiveHumanFlag(args), "")
	c.boolFlags["--human"], c.boolFlags["-human"] = true, true
	return c
}

func (c *command) allow(name string) {
	c.valFlags["--"+name], c.valFlags["-"+name] = true, true
}

func (c *command) text(dst *string, name string) {
	c.fs.StringVar(dst, name, "", "")
	c.allow(name)
}

// flag registers a boolean flag.
func (c *command) flag(dst *bool, name string) {
	c.fs.BoolVar(dst, name, false, "")
	c.boolFlags["--"+name], c.boolFlags["-"+name] = true, true
}

// network registers --timeout.
func (c *command) network() {
	c.fs.DurationVar(&c.timeout, "timeout", dir3.DefaultTimeout, "")
	c.allow("timeout")
}

// paging registers --limit and --offset.
func (c *command) paging() {
	c.fs.StringVar(&c.limitRaw, "limit", strconv.Itoa(dir3.DefaultLimit), "")
	c.fs.StringVar(&c.offsetRaw, "offset", "0", "")
	c.allow("limit")
	c.allow("offset")
}

func (c *command) parse(args []string) error {
	pos, err := parseFlags(c.fs, args, c.boolFlags, c.valFlags)
	if err != nil {
		return err
	}
	switch {
	case c.argName == "" && len(pos) > 0:
		return &dir3.ValidationError{Message: fmt.Sprintf("%s does not accept positional arguments (run 'dir3 help %s')", c.fs.Name(), c.fs.Name())}
	case len(pos) > 1:
		return &dir3.ValidationError{Message: fmt.Sprintf("%s accepts one <%s>; quote text that contains spaces", c.fs.Name(), c.argName)}
	case len(pos) == 1:
		c.arg = pos[0]
		if err := validateFlagValue("<"+c.argName+">", c.arg); err != nil {
			return err
		}
	case c.argNeeded:
		return &dir3.ValidationError{Message: fmt.Sprintf("%s needs a <%s> (run 'dir3 help %s')", c.fs.Name(), c.argName, c.fs.Name())}
	}
	if c.valFlags["--timeout"] && c.timeout <= 0 {
		return &dir3.ValidationError{Message: "--timeout must be greater than 0"}
	}
	if c.valFlags["--limit"] {
		if c.limit, err = parseStrictBase10Int(c.limitRaw, "limit"); err != nil {
			return err
		}
		if c.offset, err = parseStrictBase10Int(c.offsetRaw, "offset"); err != nil {
			return err
		}
	}
	return nil
}

// runQuery fetches a result within the command timeout and writes it as JSON or text.
func runQuery[T any](ctx context.Context, a *App, c *command, fetch func(context.Context) (T, error), render func(*humanWriter, T)) int {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	res, err := fetch(reqCtx)
	if err == nil {
		if c.human {
			var h humanWriter
			render(&h, res)
			err = writeBytesContext(reqCtx, a.Stdout, h.buf.Bytes())
		} else {
			err = writeJSON(reqCtx, a.Stdout, res)
		}
	}
	if err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	return ExitOK
}

func splitScopes(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	for i, p := range parts {
		if parts[i] = strings.TrimSpace(p); parts[i] == "" {
			return nil, &dir3.ValidationError{Message: "--scope has an empty name"}
		}
	}
	return parts, nil
}

func (a *App) runSearch(ctx context.Context, args []string) int {
	var q dir3.SearchQuery
	var scopes string
	c := newCommand("search", args)
	c.argName = "text"
	c.network()
	c.paging()
	c.text(&scopes, "scope")
	c.text(&q.Parent, "parent")
	c.text(&q.Province, "province")
	c.text(&q.Type, "type")
	err := c.parse(args)
	if err == nil {
		q.Scopes, err = splitScopes(scopes)
	}
	if err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	q.Query, q.Limit, q.Offset = c.arg, c.limit, c.offset
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.UnitsResult, error) { return a.Client.Search(ctx, q) }, renderUnits)
}

func (a *App) runNIF(ctx context.Context, args []string) int {
	var q dir3.NIFQuery
	var scopes string
	c := newCommand("nif", args)
	c.argName, c.argNeeded = "nif", true
	c.network()
	c.paging()
	c.text(&scopes, "scope")
	err := c.parse(args)
	if err == nil {
		q.Scopes, err = splitScopes(scopes)
	}
	if err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	q.NIF, q.Limit, q.Offset = c.arg, c.limit, c.offset
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.UnitsResult, error) { return a.Client.NIF(ctx, q) }, renderUnits)
}

func (a *App) runGet(ctx context.Context, args []string) int {
	c := newCommand("get", args)
	c.argName, c.argNeeded = "code", true
	c.network()
	if err := c.parse(args); err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.GetResult, error) { return a.Client.Get(ctx, c.arg) }, renderGet)
}

func (a *App) runTree(ctx context.Context, args []string) int {
	c := newCommand("tree", args)
	c.argName, c.argNeeded = "code", true
	c.network()
	c.paging()
	if err := c.parse(args); err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	q := dir3.TreeQuery{Code: c.arg, Limit: c.limit, Offset: c.offset}
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.TreeResult, error) { return a.Client.Tree(ctx, q) }, renderTree)
}

func (a *App) runOffices(ctx context.Context, args []string) int {
	var q dir3.OfficesQuery
	c := newCommand("offices", args)
	c.argName = "text"
	c.network()
	c.paging()
	c.text(&q.Scope, "scope")
	c.text(&q.Province, "province")
	c.text(&q.Community, "community")
	c.text(&q.Unit, "unit")
	c.flag(&q.SIROnly, "sir")
	if err := c.parse(args); err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	q.Query, q.Limit, q.Offset = c.arg, c.limit, c.offset
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.OfficesResult, error) { return a.Client.Offices(ctx, q) }, renderOffices)
}

func (a *App) runDatasets(ctx context.Context, args []string) int {
	var q dir3.DatasetsQuery
	var scopes string
	c := newCommand("datasets", args)
	c.network()
	c.text(&scopes, "scope")
	err := c.parse(args)
	if err == nil {
		q.Scopes, err = splitScopes(scopes)
	}
	if err != nil {
		return writeError(ctx, a.Stderr, c.human, err)
	}
	return runQuery(ctx, a, c, func(ctx context.Context) (*dir3.DatasetsResult, error) { return a.Client.Datasets(ctx, q) }, renderDatasets)
}

const usageText = `dir3 - Spain DIR3 public units and registry offices CLI and read-only stdio MCP server

Usage:
  dir3 <command> [arguments] [flags]

Commands:
  search [text]      Search units by name, parent, province, or entity type
  get <code>         Show one unit, invoicing unit, or office
  tree <code>        Show the ancestors and direct children of a unit
  nif <nif>          Find the units that publish a tax number
  offices [text]     Search registry offices, by default those connected to SIR
  datasets           List the official workbooks that are published now
  mcp                Run the read-only JSON-RPC 2.0 MCP server over stdio
  version            Print the CLI version
  help [command]     Show general or per-command help

Common flags:
  --human            Terminal-safe text with a Source footer (default: JSON)
  --timeout <dur>    Deadline for the whole command (default: 60s)
  --limit <n>        Rows per page, 1..500 (default: 50); not for get and datasets
  --offset <n>       Matching rows to skip (default: 0); not for get and datasets

Environment:
  DIR3_BASE_URL      Loopback-only override for testing (http://localhost:<port>,
                     127.0.0.1, or [::1]); blank or other values fail with exit code 2.

Attribution:
  ` + dir3.AttributionText + `
  ` + dir3.LicenseURL + `

Exit codes:
  0  Success (a search without matches is a success)
  1  Upstream, network, rate-limit (403/429), malformed workbook, or output error
  2  Invalid arguments or invalid DIR3_BASE_URL
  3  No published workbook contains the requested code
`

const pagingHelp = "  --limit <n>            Rows per page, 1..500 (default 50)\n" +
	"  --offset <n>           Matching rows to skip (default 0)\n"

const commonHelp = "  --human                Text output instead of JSON\n" +
	"  --timeout <dur>        Deadline for the whole command (default 60s)\n"

const unitScopeHelp = "  --scope <a,b>          Workbooks to read, separated by commas:\n" +
	"                         age, ccaa, eell, universidades, justicia, instituciones,\n" +
	"                         camaras (chambers of commerce), gal (local action groups),\n" +
	"                         ugep-age, ugep-ccaa, ugep-eell, ugep-universidades,\n" +
	"                         ugep-instituciones, or ugep for every invoicing workbook.\n" +
	"                         Default: the first eight. Fewer scopes are faster.\n"

var commandHelp = map[string]string{
	"search": "Usage: dir3 search [text] [--scope <a,b>] [--parent <code>] [--province <name>] [--type <code>]\n" +
		"Search units. Every word must appear in the name; case and accents are ignored.\n" +
		"A text or --parent is required.\n\n" +
		unitScopeHelp +
		"  --parent <code>        Only units that depend directly on this unit. With --scope ugep:\n" +
		"                         its invoicing units\n" +
		"  --province <name>      Name or INE code. Only the eell workbook publishes it, so the\n" +
		"                         default scope becomes eell. Local units with a blank province,\n" +
		"                         such as the comarcas, are left out and counted in a warning.\n" +
		"  --type <code>          Entity type: " + strings.Join(dir3.EntityTypes[:17], ", ") + ",\n" +
		"                         " + strings.Join(dir3.EntityTypes[17:], ", ") + "\n" +
		pagingHelp + commonHelp,
	"get": "Usage: dir3 get <code>\n" +
		"Show one record. The prefix selects the workbook: E, EA, A, L, LA, U, J, and I are\n" +
		"units; CC chambers; GA local action groups; GE invoicing units; O offices.\n" +
		"Exit code 3 means that no published workbook contains the code.\n\n" + commonHelp,
	"tree": "Usage: dir3 tree <code>\n" +
		"Show the ancestors of a unit, root first, and one page of its direct children.\n" +
		"Children are organic units only. To include chambers of commerce and local action\n" +
		"groups, use 'dir3 search --parent <code>'; add --scope ugep for invoicing units.\n\n" +
		pagingHelp + commonHelp,
	"nif": "Usage: dir3 nif <nif> [--scope <a,b>]\n" +
		"Find the units that publish an entity tax number, highest units first.\n\n" +
		unitScopeHelp + pagingHelp + commonHelp,
	"offices": "Usage: dir3 offices [text] [--province <name>] [--community <name>] [--unit <code>]\n" +
		"                    [--scope <list>] [--sir]\n" +
		"Search registry offices. The workbooks do not publish addresses or telephone numbers.\n\n" +
		"  --scope <list>         oficinas-sir (default), oficinas-age, oficinas-ccaa,\n" +
		"                         oficinas-eell, oficinas-universidades, oficinas-justicia,\n" +
		"                         or oficinas-instituciones\n" +
		"  --province <name>      Name or INE code, such as \"A Coruña\", \"Coruña, A\", or 15;\n" +
		"                         only with oficinas-sir\n" +
		"  --community <name>     Autonomous community; only with oficinas-sir\n" +
		"  --unit <code>          Only offices that serve or belong to this unit\n" +
		"  --sir                  Only offices connected to SIR (always true in oficinas-sir)\n" +
		pagingHelp + commonHelp,
	"datasets": "Usage: dir3 datasets [--scope <a,b>]\n" +
		"List the workbooks found on the PAE downloads page.\n\n" +
		"  --scope <a,b>          Download these workbooks to read their date and row count:\n" +
		"                         any scope name shown by this command, or ugep\n" + commonHelp,
	"mcp":     "Usage: dir3 mcp\nRun the read-only JSON-RPC 2.0 MCP server over stdin/stdout (one JSON message per line).\n",
	"version": "Usage: dir3 version [--human]\nPrint the CLI version.\n",
	"help":    "Usage: dir3 help [command]\nShow general help or the help of one command.\n",
}
