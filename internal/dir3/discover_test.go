package dir3

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AbrahamCete/dir3-cli/internal/dir3test"
)

func TestClassifyFile(t *testing.T) {
	for file, want := range map[string]string{
		"Listado Unidades AGE.xlsx":                     "age",
		"Listado Unidades CCAA.xlsx":                    "ccaa",
		"Listado Unidades Institucionales.xlsx":         "instituciones",
		"Listado-unidades-organicas-Justicia.xlsx":      "justicia",
		"listado-oficinas-CCAA.xlsx":                    "oficinas-ccaa",
		"Listado Oficinas Administracion Justicia.xlsx": "oficinas-justicia",
		"Listado de oficinas SIR.xlsx":                  ScopeSIR,
		"Listado-UGEP-EELL.xlsx":                        "ugep-eell",
		"Listado UGEP Institucionles.xlsx":              "ugep-instituciones",
		"Listado Cámaras de Comercio.xlsx":              "camaras",
		"Listados Grupos Accion Local-xslx.xlsx":        "gal",
		"Listado Unidades Marte.xlsx":                   "",
		"Listado UGEP Justicia.xlsx":                    "",
		"Catalogo de Tipos de Unidad Organica.xlsx":     "",
		"DIR3-USU-12102-provision-oficinas-v1-5.xlsx":   "",
		"Listado provision unidades AGE plantilla.xlsx": "",
		"---.xlsx": "",
	} {
		if scope, _ := classifyFile(file); scope != want {
			t.Errorf("%s = %q, want %q", file, scope, want)
		}
	}
}

func TestParseDownloadsIgnoresUnsafeLinks(t *testing.T) {
	const good = "/ctt/resources/Soluciones/238/Descargas/Listado%20Unidades%20AGE.xlsx?idIniciativa=238&amp;idElemento=2741"
	const file = "Listado%20Unidades%20CCAA.xlsx"
	page := `<a href="` + good + `"><a HREF = '` + good + `'>`
	for _, bad := range []string{
		"https://evil.example" + good,
		"//evil.example" + good,
		"http://administracionelectronica.gob.es" + good,
		"https://user@administracionelectronica.gob.es" + good,
		"/ctt/resources/Soluciones/238/Descargas/../" + file + "?idIniciativa=238&idElemento=1",
		"/ctt/resources/Soluciones/238/Descargas/a%2f" + file + "?idIniciativa=238&idElemento=1",
		"/other/" + file + "?idIniciativa=238&idElemento=1",
		"/ctt/resources/Soluciones/238/Descargas/" + file,
		"/ctt/resources/Soluciones/238/Descargas/" + file + "?idIniciativa=238&idElemento=x",
		"/ctt/resources/Soluciones/238/Descargas/" + file + "?idIniciativa=238&idElemento=1&next=2",
		"/ctt/resources/Soluciones/238/Descargas/" + file + "?idIniciativa=238&idElemento=1#f",
		"/ctt/resources/Soluciones/238/Descargas/&#x202e;" + file + "?idIniciativa=238&idElemento=1",
		"javascript:alert(1)",
	} {
		page += `<a href="` + bad + `">`
	}
	links, err := parseDownloads([]byte(page), DefaultBaseURL)
	if err != nil || len(links) != 1 || links[0].scope != "age" || links[0].elementID != "2741" {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if links[0].target != strings.ReplaceAll(good, "&amp;", "&") {
		t.Errorf("target = %s", links[0].target)
	}
	absolute := `<a href="` + DefaultBaseURL + good + `">`
	if links, err := parseDownloads([]byte(absolute), DefaultBaseURL); err != nil || len(links) != 1 {
		t.Errorf("absolute same-origin link: %+v, %v", links, err)
	}
	for _, body := range []string{"", "<html>maintenance</html>", "\xff"} {
		if _, err := parseDownloads([]byte(body), DefaultBaseURL); err == nil {
			t.Errorf("%q accepted", body)
		}
	}
}

func TestDatasets(t *testing.T) {
	c, srv := newTestClient(t)
	res, err := c.Datasets(context.Background(), DatasetsQuery{})
	if err != nil || len(res.Datasets) != len(srv.Files) || srv.Hits.Load() != 1 {
		t.Fatalf("%d datasets, %v, %d requests", len(res.Datasets), err, srv.Hits.Load())
	}
	if res.DatasetDate != nil || !codes(res.Warnings)["dataset_date_requires_download"] {
		t.Errorf("date %s, warnings %v", text(res.DatasetDate), res.Warnings)
	}
	res, err = c.Datasets(context.Background(), DatasetsQuery{Scopes: []string{"eell", "ugep"}})
	if err != nil || srv.Hits.Load() != 1+6 {
		t.Fatalf("%v after %d requests", err, srv.Hits.Load())
	}
	for _, d := range res.Datasets {
		read := text(d.Scope) == "eell" || strings.HasPrefix(text(d.Scope), "ugep-")
		if (d.Rows != nil) != read || (d.DatasetDate != nil) != read {
			t.Errorf("%s: rows %v, date %s", d.File, d.Rows, text(d.DatasetDate))
		}
	}
}

func TestScopeMissingFromThePage(t *testing.T) {
	c, srv := newTestClient(t)
	srv.Files = srv.Files[:1]
	var up *UpstreamError
	if _, err := c.Get(context.Background(), "L01280796"); !errors.As(err, &up) || !strings.Contains(up.Message, "no longer lists") {
		t.Fatalf("err = %v", err)
	}
}

func TestRepeatedWorkbookIsReported(t *testing.T) {
	c, srv := newTestClient(t)
	old := *srv.File("Listado Unidades EELL.xlsx")
	old.ID = "1"
	srv.Files = append(srv.Files, &old)
	res, err := c.Get(context.Background(), "L01280796")
	if err != nil || !codes(res.Warnings)["ambiguous_dataset"] || !strings.HasSuffix(res.Source.Workbooks[0].URL, "idElemento=2744") {
		t.Fatalf("%+v, %v", res, err)
	}
	if want := srv.URL + dir3test.Href(srv.File("Listado Unidades EELL.xlsx")); res.Source.Workbooks[0].URL != want {
		t.Errorf("URL = %s, want %s", res.Source.Workbooks[0].URL, want)
	}
}
