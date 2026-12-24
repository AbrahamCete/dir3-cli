package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/AbrahamCete/dir3-cli/internal/dir3"
	"github.com/AbrahamCete/dir3-cli/internal/safe"
)

func writeJSON(ctx context.Context, w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return writeBytesContext(ctx, w, safe.WireEscapeJSON(buf.Bytes()))
}

// humanWriter builds terminal output. Every line is sanitized as a whole, so upstream
// text can never reach the terminal raw.
type humanWriter struct{ buf bytes.Buffer }

func (h *humanWriter) line(format string, args ...any) {
	h.buf.WriteString(safe.SanitizeText(fmt.Sprintf(format, args...)))
	h.buf.WriteByte('\n')
}

func (h *humanWriter) page(p dir3.Page) {
	h.line("Matched: %d  Returned: %d  Offset: %d", p.TotalMatched, p.Returned, p.Offset)
	if p.NextOffset != nil {
		h.line("Next page: --offset %d", *p.NextOffset)
	}
}

func (h *humanWriter) footer(m dir3.Meta) {
	h.line("Dataset date: %s", textOr(m.DatasetDate))
	for _, w := range m.Warnings {
		h.line("Warning [%s]: %s", w.Code, w.Message)
	}
	h.line("Source: %s (%s)", m.Source.Attribution, m.Source.License)
	h.line("%s", m.Source.Origin)
	if m.Source.Transport == dir3.TransportLocalLoopbackOverride {
		h.line("Notice: DIR3_BASE_URL loopback override active; data was fetched from a local loopback server, not from the PAE.")
	}
}

func textOr(p *string) string {
	if p == nil {
		return "N/A"
	}
	return *p
}

// field prints a labelled value and skips missing ones.
func (h *humanWriter) field(label string, p *string) {
	if p != nil {
		h.line("  %-22s %s", label+":", *p)
	}
}

func (h *humanWriter) flagField(label string, p *bool) {
	if p != nil {
		h.line("  %-22s %s", label+":", map[bool]string{true: "yes", false: "no"}[*p])
	}
}

// ref prints a code with its name.
func (h *humanWriter) ref(label string, code, name *string) {
	if code != nil {
		h.line("  %-22s %s %s", label+":", *code, textOr(name))
	}
}

func renderUnits(h *humanWriter, r *dir3.UnitsResult) {
	h.line("Scopes: %s", strings.Join(r.Scopes, ", "))
	h.page(r.Page)
	for _, u := range r.Units {
		over, name := u.ParentCode, u.ParentName
		if over == nil {
			over, name = u.ResponsibleCode, u.ResponsibleName
		}
		h.line("  %s | %s | NIF %s | under %s %s", u.Code, u.Name, textOr(u.NIF), textOr(over), textOr(name))
	}
	h.footer(r.Meta)
}

func renderGet(h *humanWriter, r *dir3.GetResult) {
	if r.Unit != nil {
		h.unit(r.Unit)
	}
	if r.Office != nil {
		h.office(r.Office)
	}
	h.footer(r.Meta)
}

func (h *humanWriter) unit(u *dir3.Unit) {
	h.line("%s  %s", u.Code, u.Name)
	h.line("  %-22s %s (%s)", "Kind:", u.Kind, u.Scope)
	h.field("Administration", u.AdministrationLevel)
	h.field("Entity type", u.EntityType)
	h.field("Status", u.Status)
	h.field("NIF", u.NIF)
	h.field("Created (DD/MM/YY)", u.CreationDateRaw)
	if u.HierarchyLevel != nil {
		h.line("  %-22s %d", "Hierarchy level:", *u.HierarchyLevel)
	}
	h.ref("Parent", u.ParentCode, u.ParentName)
	h.ref("Root", u.RootCode, u.RootName)
	h.ref("Public law entity", u.PublicEntityCode, u.PublicEntityName)
	h.ref("Responsible unit", u.ResponsibleCode, u.ResponsibleName)
	h.field("Province", u.Province)
	h.field("Contacts", u.Contacts)
}

func (h *humanWriter) office(o *dir3.Office) {
	h.line("%s  %s", o.Code, o.Name)
	h.field("Administration", o.AdministrationLevel)
	h.field("Office type", o.OfficeType)
	h.field("Status", o.Status)
	h.field("Community", o.AutonomousCommunity)
	h.field("Province", o.Province)
	h.ref("Responsible unit", o.ResponsibleCode, o.ResponsibleName)
	h.ref("Parent office", o.ParentOfficeCode, o.ParentOfficeName)
	h.flagField("SIR", o.SIR)
	h.flagField("Registration", o.Registration)
	h.flagField("Information", o.Information)
	h.flagField("Processing", o.Processing)
	h.flagField("Electronic registry", o.ElectronicRegistry)
	h.field("Created (DD/MM/YY)", o.CreationDateRaw)
	if o.ServedUnitCount != nil {
		h.line("  Serves %d units:", *o.ServedUnitCount)
		h.units(o.ServedUnits)
		if o.ServedUnitsTruncated {
			h.line("    (only the first %d are shown)", len(o.ServedUnits))
		}
	}
	if len(o.RelatedUnits) > 0 {
		h.line("  Related units:")
		h.units(o.RelatedUnits)
	}
}

func (h *humanWriter) units(refs []dir3.UnitRef) {
	for _, u := range refs {
		h.line("    %s %s", u.Code, textOr(u.Name))
	}
}

func renderTree(h *humanWriter, r *dir3.TreeResult) {
	depth := 0
	node := func(code, name string) {
		h.line("%s%s  %s", strings.Repeat("  ", depth), code, name)
		depth++
	}
	if !r.AncestorsComplete {
		h.line("(the published chain of ancestors is incomplete)")
	}
	for _, n := range r.Ancestors {
		node(n.Code, n.Name)
	}
	node(r.Unit.Code+" *", r.Unit.Name)
	for _, n := range r.Children.Units {
		h.line("%s%s  %s", strings.Repeat("  ", depth), n.Code, n.Name)
	}
	h.line("Direct children:")
	h.page(r.Children.Page)
	h.footer(r.Meta)
}

func renderOffices(h *humanWriter, r *dir3.OfficesResult) {
	h.line("Scope: %s", r.Scope)
	h.page(r.Page)
	for _, o := range r.Offices {
		if o.ServedUnitCount != nil {
			h.line("  %s | %s | %s | %s | serves %d units", o.Code, o.Name, textOr(o.Province), textOr(o.AutonomousCommunity), *o.ServedUnitCount)
			continue
		}
		sir := "SIR unknown"
		if o.SIR != nil {
			sir = map[bool]string{true: "SIR", false: "not in SIR"}[*o.SIR]
		}
		h.line("  %s | %s | %s %s | %s", o.Code, o.Name, textOr(o.ResponsibleCode), textOr(o.ResponsibleName), sir)
	}
	h.footer(r.Meta)
}

func renderDatasets(h *humanWriter, r *dir3.DatasetsResult) {
	for _, d := range r.Datasets {
		rows := "N/A"
		if d.Rows != nil {
			rows = strconv.Itoa(*d.Rows)
		}
		scope := "-"
		if d.Scope != nil {
			scope = *d.Scope
		}
		h.line("  %-22s %-11s %s | date %s | rows %s", scope, d.Kind, d.File, textOr(d.DatasetDate), rows)
	}
	h.footer(r.Meta)
}
