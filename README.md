# dir3-cli

Command line tool and read-only MCP server for DIR3, Spain's official directory of public
administration units and registry offices. It reads the workbooks that the Portal de
Administración Electrónica (PAE) publishes at
<https://administracionelectronica.gob.es/ctt/dir3/descargas>.

It has no dependencies outside the Go standard library, needs no API key, and never writes
to disk.

## Install

```bash
CGO_ENABLED=0 go build -o dir3 ./cmd/dir3   # Go 1.24 or later
```

Releases provide archives for Linux, macOS, and Windows (`amd64` and `arm64`) with
`checksums.txt`.

## Usage

```bash
# Find a unit by name, then read it
dir3 search "ayuntamiento madrid" --scope eell
dir3 get L01280796

# Where does it sit, and what depends on it?
dir3 tree E05251701 --human

# Which units use this tax number?
dir3 nif P2807900B --scope eell

# FACe invoicing units (UGEP) of a public body
dir3 search --scope ugep --parent EA0001296

# Registry offices connected to SIR
dir3 offices --province "A Coruña"
dir3 offices --unit L01280796

# What does the PAE publish now, and how old is it?
dir3 datasets
dir3 datasets --scope age,oficinas-sir
```

Output is JSON. Add `--human` for text. Run `dir3 help <command>` for every flag.

| Flag | Meaning |
| --- | --- |
| `--limit`, `--offset` | Page of results (default 50, maximum 500). `next_offset` gives the next page. Not available in `get` and `datasets`. |
| `--timeout` | Deadline for the whole command (default `60s`) |
| `--human` | Text output with a `Source:` footer |

| Exit code | Meaning |
| --- | --- |
| `0` | Success, also when a search has no matches |
| `1` | Upstream, network, rate limit (`403`/`429`), malformed workbook, or output error |
| `2` | Invalid arguments or invalid `DIR3_BASE_URL` |
| `3` | No published workbook contains the code |

### Scopes

Each scope is one workbook, and a command downloads only the ones that it needs. `search`
and `nif` read all eight unit workbooks (about 8 MB) unless `--scope` selects fewer.

| Scopes | Content | Code prefix |
| --- | --- | --- |
| `age`, `ccaa`, `eell` | State, regional, and local units | `E`/`EA`, `A`, `L`/`LA` |
| `universidades`, `justicia`, `instituciones` | Universities, justice, other institutions | `U`, `J`, `I` |
| `camaras`, `gal` | Chambers of commerce, local action groups | `CC`, `GA` |
| `ugep`, or `ugep-age`, `ugep-ccaa`, `ugep-eell`, `ugep-universidades`, `ugep-instituciones` | Invoicing units | `GE` |
| `oficinas-sir` | Offices connected to the registry interchange system | `O` |
| `oficinas-age`, `oficinas-ccaa`, `oficinas-eell`, `oficinas-universidades`, `oficinas-justicia`, `oficinas-instituciones` | Offices by administration | `O` |

## Read the data correctly

- **The workbooks are snapshots.** The server sends no modification date, so `dataset_date`
  comes from the ZIP entry of the data sheet. It is the oldest date when a response uses
  several workbooks; `source.workbooks` has each one. A `stale_dataset` warning appears
  after 90 days.
- **No addresses or telephone numbers.** The workbooks do not publish them for offices.
  Local units can have a `contacts` text, which is copied as published.
- **Invoicing roles are not published.** The UGEP workbooks do not say whether a unit is an
  Oficina Contable, Órgano Gestor, or Unidad Tramitadora. Confirm the FACe combination with
  the public body.
- **Territory.** Only `eell` units and `oficinas-sir` offices have a province. Names are
  accepted in any usual spelling: `A Coruña`, `Coruña, A`, `Álava`, `Araba`, or `15`.
- **Units without a province.** The local workbook leaves the province blank in some rows: 231
  of 26,606 in the workbook of 29 June 2026, including all 122 comarcas. `search --province`
  cannot find them. A `units_without_province` warning says how many units matched the other
  filters but were left out. To list them, use `--scope eell` without `--province`.
- **`search --province` without `--scope`** reads only the local workbook (`eell`), because the
  others have no province. A `province_limited_to_local` warning says so.
- **Broken hierarchy.** Some justice units name themselves as their parent, and some parents
  are not listed. `tree` then returns `ancestors_complete: false` and a warning.
- **Children in other workbooks.** `tree` lists organic units only. Chambers of commerce and
  local action groups can also depend on a unit: `dir3 search --parent <code>` includes them,
  and `--scope ugep` finds invoicing units. An `organic_children_only` warning appears for
  state and institutional units.
- **SIR status.** Two lists can disagree about an office. `get` then returns the `sir` value
  of its administration's list with a `sir_status_conflict` or `not_in_sir_list` warning.
- **Dates** in `creation_date_raw` keep the published `DD/MM/YY` text, because the century is
  not published. The placeholder `99/99/99` means "no date" and becomes `null`.
- **Missing values** are `null`. Fields that only some workbooks have are left out when
  empty.

## MCP server

`dir3 mcp` serves newline-delimited JSON-RPC 2.0 over stdio.

```json
{ "mcpServers": { "dir3": { "command": "dir3", "args": ["mcp"] } } }
```

| Tool | Command |
| --- | --- |
| `dir3_search_units` | `search` and `nif` |
| `dir3_get_unit` | `get` |
| `dir3_unit_tree` | `tree` |
| `dir3_search_offices` | `offices` |

All tools are read-only. Frames are limited to 2 MiB in both directions. Input also has to
fit in a 1 MiB queue, so the largest request that the server accepts is slightly under
1 MiB.

## Network behaviour

- Only `GET` requests to one origin, with an honest `User-Agent`. Redirects must keep the
  same origin, path, and query.
- Download links are read from the PAE page, never hardcoded, because the portal changes
  their identifiers.
- One retry, only after HTTP `503`, and only if `Retry-After` is absent or at most five
  seconds. Nothing else is retried.
- Workbooks are parsed as a stream, with limits of 64 ZIP entries, 16 MiB compressed, 48 MiB
  for each sheet, 16 MiB of shared strings, 64 KiB for each XML token, and 64 levels of
  nested elements.
- Up to 12 responses (32 MiB) stay in memory for 30 minutes, which helps long MCP sessions.
  `cached` shows when a workbook came from there.
- `DIR3_BASE_URL` replaces the origin for tests. It accepts only loopback addresses; blank or
  other values stop the program with exit code `2`.

## Development

```bash
gofmt -l .
go vet ./...
go test -race -cover -count=1 ./...
DIR3_LIVE=1 go test -v -count=1 -run TestLive ./...   # downloads every workbook
```

## Licences

The code is under the [MIT licence](LICENSE).

The data comes from the
**Portal de Administración Electrónica (PAE) — Directorio Común DIR3**. Its
[legal notice](https://administracionelectronica.gob.es/aviso-legal) allows commercial and
non-commercial reuse. You must cite the source, mention the date of the last update, not
distort the information, and not suggest that the public body supports your use. This
project is not an official product. See also the
[notice in Spanish](docs/reforma-digital-README.md).
