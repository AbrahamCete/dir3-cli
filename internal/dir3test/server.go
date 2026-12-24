// Package dir3test provides an in-process fake of the PAE downloads for tests.
package dir3test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Paths served by Server.
const (
	IndexPath = "/ctt/dir3/descargas"
	FilesPath = "/ctt/resources/Soluciones/238/Descargas/"
)

// Modified is the ZIP time of the fixture workbooks.
var Modified = time.Date(2026, 6, 29, 12, 49, 0, 0, time.UTC)

// Sheet is a table that starts in cell B2, like the official ones. Empty cells are left
// out of the XML.
type Sheet struct {
	Name   string
	Inline bool // write inline strings instead of shared strings
	Rows   [][]string
}

// Legend has the same names as the data headers, but in one column.
var Legend = Sheet{Name: "Leyenda de campos", Rows: [][]string{
	{"C_ID_UD_ORGANICA", "Código de la UNIDAD orgánica"},
	{"C_DNM_UD_ORGANICA", "Nombre de la UNIDAD orgánica"},
	{"C_ID_UNIDAD", "Código de la unidad"},
	{"C_ID_OFICINA", "Código de la OFICINA"},
	{"C_ID_ESTADO", "Estado"},
}}

// Headers copied from the official workbooks, with their repeated names, table aliases,
// spelling mistakes, and the fused column of the AGE invoicing workbook.
var (
	UnitHeader = []string{"C_ID_UD_ORGANICA", "C_DNM_UD_ORGANICA", "C_ID_NIVEL_ADMON", "C_ID_TIPO_ENT_PUBLICA", "N_NIVEL_JERARQUICO",
		"C_ID_DEP_UD_SUPERIOR", "C_DNM_UD_ORGANICA", "C_ID_DEP_UD_PRINCIPAL", "C_DNM_UD_ORGANICA", "B_SW_DEP_EDP_PRINCIPAL",
		"C_ID_DEP_EDP_PRINCIPAL", "EDP.C_DNM_UD_ORGANICA", "C_ID_ESTADO", "D_VIG_ALTA_OFICIAL", "NIF_CIF"}
	LocalHeader = []string{"C_ID_UD_ORGANICA", "C_DNM_UD_ORGANICA", "C_ID_NIVEL_ADMON", "C_ID_TIPO_ENT_PUBLICA", "N_NIVEL_JERARQUICO",
		"C_ID_AMB_PROVINCIA", "C_DESC_PROV", "C_ID_DEP_UD_SUPERIOR", "C_DNM_UD_ORGANICA", "C_ID_DEP_UD_PRINCIPAL", "C_DNM_UD_ORGANICA",
		"B_SW_DEP_EDP_PRINCIPAL", "C_ID_DEP_EDP_PRINCIPAL", "C_DNM_UD_ORGANICA", "C_ID_ESTADO", "D_VIG_ALTA_OFICIAL", "NIF_CIF", "CONTACTOS"}
	SimpleHeader   = []string{"C_ID_UNIDAD ", "C_DNM_UNIDAD", "C_ID_NIVEL_ADMINISTRACION", "C_ID_UNIDAD_RESPONSABLE", "C_DNM_UD_ORGANICA", "UN.C_ID_ESTADO", "D_VIG_CREACION", "UN.NIF_CIF"}
	FusedHeader    = []string{"C_ID_UNIDAD", "C_DNM_UNIDAD", "C_ID_NIVEL_ADMINISTRACION", "C_ID_UNIDAD_RESPONSABLE", "C_DNM_UD_ORGANICAC_ID_ESTADO", "D_VIG_CREACION", "NIF_CIF"}
	OfficeHeader   = []string{"C_ID_OFICINA", "C_DNM_OFICINA", "C_ID_NIVEL_ADMINISTRACION", "C_ID_TIPO_OFICINA", "C_ID_UNIDAD_RESPONSABLE", "C_DNM_UD_ORGANICA", "C_ID_DEP_OFICINA", "C_DNM_OFICINA", "B_OFICINA_REGISTRO", "B_OFICINA_INFORMACION", "B_OFICINA_TRAMITACION", "B_REG_ELECTRONICO", "B_SIR", "C_ID_ESTADO", "D_VIG_CREACION"}
	RelationHeader = []string{"C_ID_OFICINA", "OFI.C_DNM_OFICINA", "C_ID_UD_ORGANICA", "C_DNM_UD_ORGANICA"}
	SIRHeader      = []string{"CÓD. OFICINA", "DENOMINACIÓN DE OFICINA", "CÓD. UNIDAD/ENTIDAD", "DENOMINACIÓN UNIDAD/ENTIDAD", "NIVEL DE AMINISTRACIÓN", "COMUNIDAD AUTÓNOMA", "PROVINCIA"}
)

// Data puts a header over its rows.
func Data(header []string, rows ...[]string) Sheet {
	return Sheet{Name: "Datos", Rows: append([][]string{header}, rows...)}
}

// File is one workbook of the fake portal.
type File struct {
	Name string
	ID   string
	Body []byte
}

// Files returns the default workbooks. The rows follow real records.
func Files() []*File {
	offices := func(id string, rows ...[]string) *File {
		relations := Data(RelationHeader, []string{"O00000672", "Registro General del Ayuntamiento de Madrid", "LA0000812", "Intervención General"})
		return &File{ID: id, Body: XLSX(Legend, Data(OfficeHeader, rows...), relations)}
	}
	units := func(id string, header []string, rows ...[]string) *File {
		return &File{ID: id, Body: XLSX(Legend, Data(header, rows...))}
	}
	name := func(f *File, name string) *File { f.Name = name; return f }
	return []*File{
		name(units("2741", UnitHeader,
			[]string{"EA0008567", "Presidencia del Gobierno", "1", "MN", "1", "EA9999999", "Administracion del Estado", "EA0008567", "Presidencia del Gobierno", "N", "", "", "V", "", "S2811001C"},
			[]string{"EA0054947", "Oficina de Asuntos Económicos y G20", "1", "MN", "2", "EA0008567", "Presidencia del Gobierno", "EA0008567", "Presidencia del Gobierno", "N", "", "", "V", "27/11/23", "S2811001C"},
			[]string{"EA0001296", "Autoridad Portuaria de Alicante", "1", "AP", "2", "EA0008567", "Presidencia del Gobierno", "EA0008567", "Presidencia del Gobierno", "S", "EA0001296", "Autoridad Portuaria de Alicante", "V", "", "Q0367005F"},
			[]string{"EA9999999", "Administracion del Estado", "1", "", "0", "EA9999999", "Administracion del Estado", "EA9999999", "Administracion del Estado", "N", "", "", "V"},
		), "Listado Unidades AGE.xlsx"),
		name(units("2742", UnitHeader,
			[]string{"A01002820", "Junta de Andalucía", "2", "", "1", "A99999999", "Comunidades Autonomas", "A01002820", "Junta de Andalucía", "N", "", "", "V", "", "S4111001F"},
			[]string{"A99999999", "Comunidades Autonomas", "2", "", "0", "A99999999", "Comunidades Autonomas", "A99999999", "Comunidades Autonomas", "N", "", "", "V"},
		), "Listado Unidades CCAA.xlsx"),
		name(units("2744", LocalHeader,
			[]string{"L01280730", "Ayuntamiento de Humanes de Madrid", "3", "AY", "1", "28", "Madrid", "LA9999999", "Entidades Locales", "L01280730", "Ayuntamiento de Humanes de Madrid", "N", "", "", "V", "", "P2807300E"},
			[]string{"L01280796", "Ayuntamiento de Madrid", "3", "AY", "1", "28", "Madrid", "LA9999999", "Entidades Locales", "L01280796", "Ayuntamiento de Madrid", "N", "", "", "V", "", "P2807900B", "ccinstitucional@munimadrid.es"},
			[]string{"LA0000812", "Intervención  General\t", "3", "AY", "2", "28", "Madrid", "L01280796", "Ayuntamiento de Madrid", "L01280796", "Ayuntamiento de Madrid", "N", "", "", "V", "", "P2807900B"},
			[]string{"L01150309", "Ayuntamiento de Coruña, A", "3", "AY", "1", "15", "Coruña, A", "LA9999999", "Entidades Locales", "L01150309", "Ayuntamiento de Coruña, A", "N", "", "", "V", "", "P1503000J"},
			[]string{"LA9999999", "Entidades Locales", "3", "", "0", "", "", "LA9999999", "Entidades Locales", "LA9999999", "Entidades Locales", "N", "", "", "V"},
		), "Listado Unidades EELL.xlsx"),
		name(units("2808", UnitHeader,
			[]string{"U00100001", "Universidad de Alicante", "4", "UN", "1", "U99999999", "Universidades", "U00100001", "Universidad de Alicante", "N", "", "", "V", "30/10/79", "Q0332001G"},
		), "Listado Unidades Universidades.xlsx"),
		name(units("2810", UnitHeader,
			[]string{"I99999996", "Grupos de Acción Local", "5", "", "1", "I99999999", "Institucionales", "I99999996", "Grupos de Acción Local", "N", "", "", "V"},
			[]string{"I99999999", "Institucionales", "5", "", "0", "I99999999", "Institucionales", "I99999999", "Institucionales", "N", "", "", "V"},
		), "Listado Unidades Institucionales.xlsx"),
		name(units("7326", append(UnitHeader[:len(UnitHeader):len(UnitHeader)], "CARGADOR"),
			[]string{"J00036207", "Servicio Común General de Donostia-San Sebastián", "6", "", "5", "J00036207", "Servicio Común General de Donostia-San Sebastián", "J99999998", "Organismos de Justicia", "N", "", "", "V", "", "", "N"},
			[]string{"J00023358", "Servicio Común de Actos de Comunicación de Oviedo", "6", "", "7", "J00023086", "Juzgado Decano de Oviedo", "J99999998", "Organismos de Justicia", "N", "", "", "V", "", "", "S"},
			[]string{"J00000001", "Ciclo A", "6", "", "3", "J00000002", "Ciclo B", "J99999998", "Organismos de Justicia", "N", "", "", "V"},
			[]string{"J00000002", "Ciclo B", "6", "", "2", "J00000001", "Ciclo A", "J99999998", "Organismos de Justicia", "N", "", "", "V"},
		), "Listado-unidades-organicas-Justicia.xlsx"),
		name(offices("2745",
			[]string{"O00000318", "Registro Electrónico General de la AGE", "1", "1", "EA0000000", "Registro Electrónico General de la AGE", "", "", "S", "N", "N", "S", "S", "V"},
			[]string{"O00003388", "CORREOS ADRA", "1", "", "EA0023336", "CORREOS ADRA", "", "", "N", "N", "N", "", "S", "V"},
		), "Listado Oficinas AGE.xlsx"),
		name(offices("10669", []string{"O00022914", "Registro de la Delegación del Gobierno en Cádiz", "2", "1", "A01004401", "Delegación del Gobierno en Cádiz", "", "", "S", "N", "N", "N", "N", "V"}), "listado-oficinas-CCAA.xlsx"),
		name(offices("2807",
			[]string{"O00000672", "Registro General del Ayuntamiento de Madrid", "3", "1", "L01280796", "Ayuntamiento de Madrid", "", "", "S", "S", "N", "N", "S", "V", "22/09/20"},
			[]string{"O00000999", "Registro Auxiliar de Humanes", "3", "2", "L01280730", "Ayuntamiento de Humanes de Madrid", "O00000672", "Registro General del Ayuntamiento de Madrid", "S", "N", "N", "", "N", "V"},
		), "Listado Oficinas EELL.xlsx"),
		name(offices("2809", []string{"O00008073", "Registro General de la Universidad de Alicante", "4", "1", "U00100001", "Universidad de Alicante", "", "", "S", "N", "N", "N", "S", "V"}), "Listado Oficinas Universidades.xlsx"),
		name(offices("2811", []string{"O00043605", "Registro General del Defensor del Pueblo", "5", "1", "I00000001", "Defensor del Pueblo", "", "", "S", "S", "S", "", "S", "V"}), "Listado Oficinas Institucionales.xlsx"),
		name(offices("23813", []string{"O00033749", "Registro General Fiscalía de Menores Zaragoza", "6", "1", "J00000096", "Fiscalía de Menores Zaragoza", "", "", "S", "N", "N", "N", "S", "V", "27/01/22"}), "Listado Oficinas Administracion Justicia.xlsx"),
		name(units("2740", SIRHeader,
			[]string{"O00003388", "CORREOS ADRA", "EA0023336", "CORREOS ADRA", "Administración del Estado", "Andalucía", "Almería"},
			[]string{"O00000672", "Registro General del Ayuntamiento de Madrid", "L01280796", "Ayuntamiento de Madrid", "Administración Local", "Comunidad de Madrid", "Madrid"},
			[]string{"O00000672", "Registro General del Ayuntamiento de Madrid", "LA0000812", "Intervención General", "Administración Local", "Comunidad de Madrid", "Madrid"},
			[]string{"O00005766", "CORREOS ALFARO", "EA0023417", "CORREOS ALFARO", "Administración del Estado", "La Rioja", "Rioja, La"},
			[]string{"O00002799", "CORREOS ARES", "EA0023500", "CORREOS ARES", "Administración del Estado", "Galicia", "Coruña, A"},
			[]string{"O00005000", "CORREOS ALTEA", "EA0023600", "CORREOS ALTEA", "Administración del Estado", "Comunitat Valenciana", "Alacant/Alicante"},
		), "Listado de oficinas SIR.xlsx"),
		name(units("2888", FusedHeader,
			[]string{"GE0013742", "U.G.E. Autoridad Portuaria de Alicante", "1", "EA0001296", "Autoridad Portuaria de AlicanteV", "27/07/17", "Q0367005F"},
		), "Listado UGEP AGE.xlsx"),
		name(units("2870", SimpleHeader, []string{"GE0012610", "O.G. Patrimonio Almería Ed. Santa Isabel", "2", "A01002820", "Junta de Andalucía", "V", "14/02/17"}), "Listado UGEP CCAA.xlsx"),
		name(units("2916", SimpleHeader, []string{"GE0000105", "Contabilidad", "3", "L01280730", "Ayuntamiento de Humanes de Madrid", "V"}), "Listado-UGEP-EELL.xlsx"),
		name(units("3326", SimpleHeader, []string{"GE0002508", "Claustro General", "4", "U00100001", "Universidad de Alicante", "V"}), "Listado UGEP Universidades.xlsx"),
		name(units("3688", SimpleHeader, []string{"GE0000761", "Servicio de Regimen Economico", "5", "I99999996", "Grupos de Acción Local", "V"}), "Listado UGEP Institucionles.xlsx"),
		name(units("11415", SimpleHeader, []string{"CC0000002", "Cámara de Comercio de España", "1", "EA0008567", "Presidencia del Gobierno", "V"}), "Listado Camaras de Comercio.xlsx"),
		name(units("11771", SimpleHeader, []string{"GA0000001", "Asociación Desarrollo Sierra Morena Cordobesa", "5", "I99999996", "Grupos de Acción Local", "V", "", "G14505846"}), "Listados Grupos Accion Local-xslx.xlsx"),
		{Name: "Catalogo de Provincias.xlsx", ID: "427", Body: []byte("unused")},
		{Name: "DIR3-USU-12101-provision-unidades.xlsx", ID: "2226", Body: []byte("unused")},
	}
}

// Server is a fake portal. Change its fields before the first request.
type Server struct {
	*httptest.Server
	Hits  atomic.Int32
	Files []*File
	// Before runs first; it returns true when it has answered the request.
	Before func(w http.ResponseWriter, r *http.Request) bool
}

// New starts a fake portal with one workbook for each scope.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{Files: Files()}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// File returns the workbook with the given name.
func (s *Server) File(name string) *File {
	for _, f := range s.Files {
		if f.Name == name {
			return f
		}
	}
	panic("no fixture named " + name)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.Hits.Add(1)
	if s.Before != nil && s.Before(w, r) {
		return
	}
	if r.URL.Path == IndexPath {
		_, _ = io.WriteString(w, Index(s.Files))
		return
	}
	for _, f := range s.Files {
		if r.URL.Path == FilesPath+f.Name && r.URL.Query().Get("idElemento") == f.ID {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(f.Body)
			return
		}
	}
	http.NotFound(w, r)
}

// Href returns the published link of a file, escaped as in the official page.
func Href(f *File) string {
	return FilesPath + strings.ReplaceAll(url.PathEscape(f.Name), "+", "%20") + "?idIniciativa=238&idElemento=" + f.ID
}

// Index renders the downloads page.
func Index(files []*File) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE HTML><html lang="es"><body><a href="/ctt/resources/Soluciones/238/Descargas/Manual.pdf?idIniciativa=238&amp;idElemento=1">Manual</a>`)
	for _, f := range files {
		fmt.Fprintf(&b, "\n<a class=\"dnt-link\" href=\"%s\" title=\"x\">%s</a>", html.EscapeString(Href(f)), html.EscapeString(f.Name))
	}
	b.WriteString("</body></html>")
	return b.String()
}

// XLSX builds a workbook with the Modified time.
func XLSX(sheets ...Sheet) []byte { return XLSXAt(Modified, sheets...) }

// XLSXAt builds a workbook whose ZIP entries have the given time.
func XLSXAt(modified time.Time, sheets ...Sheet) []byte {
	parts := map[string]string{}
	var order []string
	add := func(name, body string) { parts[name] = body; order = append(order, name) }
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	var list, rels, shared strings.Builder
	index := map[string]int{}
	for i, sh := range sheets {
		// Relationship ids run backwards, so that the sheet number and the id differ.
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, esc(sh.Name), i+1, 100-i)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, 100-i, rel, i+1)
		var rows strings.Builder
		for n, row := range sh.Rows {
			fmt.Fprintf(&rows, `<row r="%d">`, n+2)
			for col, v := range row {
				ref := fmt.Sprintf("%c%d", 'B'+col, n+2)
				switch {
				case v == "":
				case sh.Inline:
					fmt.Fprintf(&rows, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, esc(v))
				default:
					id, ok := index[v]
					if !ok {
						id = len(index)
						index[v] = id
						fmt.Fprintf(&shared, `<si><t>%s</t></si>`, esc(v))
					}
					fmt.Fprintf(&rows, `<c r="%s" t="s"><v>%d</v></c>`, ref, id)
				}
			}
			rows.WriteString("</row>")
		}
		add(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), `<worksheet `+ns+`><sheetData>`+rows.String()+`</sheetData></worksheet>`)
	}
	add("xl/workbook.xml", `<workbook `+ns+` xmlns:r="`+rel+`"><sheets>`+list.String()+`</sheets></workbook>`)
	add("xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rels.String()+`</Relationships>`)
	add("xl/sharedStrings.xml", `<sst `+ns+`>`+shared.String()+`</sst>`)
	return Zip(modified, order, parts)
}

// Zip stores the parts in order.
func Zip(modified time.Time, order []string, parts map[string]string) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, name := range order {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified})
		if err != nil {
			panic(err)
		}
		_, _ = io.WriteString(w, parts[name])
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
