// Package dir3 implements a hardened, strictly read-only client for the official DIR3
// workbooks (public units, registry offices, and invoicing units) published by the PAE.
package dir3

import "time"

const (
	// DefaultBaseURL is the official PAE origin.
	DefaultBaseURL = "https://administracionelectronica.gob.es"

	// DefaultTimeout bounds one command or tool call.
	DefaultTimeout = 60 * time.Second

	// UserAgent is the honest descriptive User-Agent sent with every request.
	UserAgent = "dir3-cli/0.1 (+https://github.com/AbrahamCete/dir3-cli)"

	// AttributionText names the source of the data.
	AttributionText = "Portal de Administración Electrónica (PAE) — Directorio Común DIR3"
	// OriginText is the citation proposed by the PAE reuse conditions.
	OriginText = "Origen de los datos: Agencia Estatal de Administración Digital del Ministerio para la Transformación Digital y de la Función Pública"
	// LicenseURL is the PAE legal notice with the general reuse conditions.
	LicenseURL = "https://administracionelectronica.gob.es/aviso-legal"

	// TransportLocalLoopbackOverride marks responses obtained through DIR3_BASE_URL.
	TransportLocalLoopbackOverride = "local_loopback_override"

	downloadsPath = "/ctt/dir3/descargas"
)

// Workbook identifies one official file that was read to build a response.
type Workbook struct {
	Scope string `json:"scope"`
	File  string `json:"file"`
	URL   string `json:"url"`
	// DatasetDate and DatasetTimestamp come from the ZIP entry of the data sheet, because
	// the HTTP responses carry no Last-Modified or ETag. The timestamp has no time zone.
	DatasetDate      *string `json:"dataset_date"`
	DatasetTimestamp *string `json:"dataset_timestamp"`
	RetrievedAt      string  `json:"retrieved_at"`
	Cached           bool    `json:"cached"`
}

// Source exposes provenance and reuse conditions for every response.
type Source struct {
	Provider    string     `json:"provider"`
	Attribution string     `json:"attribution"`
	Origin      string     `json:"origin"`
	License     string     `json:"license"`
	Index       string     `json:"index"`
	Workbooks   []Workbook `json:"workbooks"`
	Transport   string     `json:"transport,omitempty"`
}

// Warning is a structured data-quality caveat.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Meta is shared by every response. DatasetDate is the oldest date among the workbooks
// that were read, or null when it is unknown.
type Meta struct {
	DatasetDate *string   `json:"dataset_date"`
	Warnings    []Warning `json:"warnings"`
	Source      Source    `json:"source"`
}

// Page describes the returned slice of all matching rows.
type Page struct {
	TotalMatched int  `json:"total_matched"`
	Offset       int  `json:"offset"`
	Limit        int  `json:"limit"`
	Returned     int  `json:"returned"`
	NextOffset   *int `json:"next_offset"`
}

// Unit is one row of a unit workbook. Fields that only some workbooks publish are omitted
// when they have no value; the others are null.
type Unit struct {
	Code                    string  `json:"code"`
	Name                    string  `json:"name"`
	Kind                    string  `json:"kind"`
	Scope                   string  `json:"scope"`
	AdministrationLevelCode *string `json:"administration_level_code"`
	AdministrationLevel     *string `json:"administration_level"`
	StatusCode              *string `json:"status_code"`
	Status                  *string `json:"status"`
	NIF                     *string `json:"nif"`
	// CreationDateRaw keeps the published DD/MM/YY text: the century is not published.
	CreationDateRaw  *string `json:"creation_date_raw"`
	EntityTypeCode   *string `json:"entity_type_code,omitempty"`
	EntityType       *string `json:"entity_type,omitempty"`
	HierarchyLevel   *int    `json:"hierarchy_level,omitempty"`
	ParentCode       *string `json:"parent_code,omitempty"`
	ParentName       *string `json:"parent_name,omitempty"`
	RootCode         *string `json:"root_code,omitempty"`
	RootName         *string `json:"root_name,omitempty"`
	InPublicEntity   *bool   `json:"in_public_law_entity,omitempty"`
	PublicEntityCode *string `json:"public_law_entity_code,omitempty"`
	PublicEntityName *string `json:"public_law_entity_name,omitempty"`
	ResponsibleCode  *string `json:"responsible_unit_code,omitempty"`
	ResponsibleName  *string `json:"responsible_unit_name,omitempty"`
	ProvinceCode     *string `json:"province_code,omitempty"`
	Province         *string `json:"province,omitempty"`
	Contacts         *string `json:"contacts,omitempty"`
	CaseFileLoader   *bool   `json:"case_file_loader,omitempty"`
}

// UnitRef is a unit named by another row.
type UnitRef struct {
	Code string  `json:"code"`
	Name *string `json:"name"`
}

// Office is a registry office. The SIR list publishes territory and served units; the
// lists by administration publish type, services, status, and hierarchy.
type Office struct {
	Code                    string    `json:"code"`
	Name                    string    `json:"name"`
	Scope                   string    `json:"scope"`
	AdministrationLevelCode *string   `json:"administration_level_code,omitempty"`
	AdministrationLevel     *string   `json:"administration_level"`
	AutonomousCommunity     *string   `json:"autonomous_community,omitempty"`
	Province                *string   `json:"province,omitempty"`
	SIR                     *bool     `json:"sir"`
	OfficeTypeCode          *string   `json:"office_type_code,omitempty"`
	OfficeType              *string   `json:"office_type,omitempty"`
	ResponsibleCode         *string   `json:"responsible_unit_code,omitempty"`
	ResponsibleName         *string   `json:"responsible_unit_name,omitempty"`
	ParentOfficeCode        *string   `json:"parent_office_code,omitempty"`
	ParentOfficeName        *string   `json:"parent_office_name,omitempty"`
	Registration            *bool     `json:"registration,omitempty"`
	Information             *bool     `json:"information,omitempty"`
	Processing              *bool     `json:"processing,omitempty"`
	ElectronicRegistry      *bool     `json:"electronic_registry,omitempty"`
	StatusCode              *string   `json:"status_code,omitempty"`
	Status                  *string   `json:"status,omitempty"`
	CreationDateRaw         *string   `json:"creation_date_raw,omitempty"`
	ServedUnitCount         *int      `json:"served_unit_count,omitempty"`
	ServedUnits             []UnitRef `json:"served_units,omitempty"`
	ServedUnitsTruncated    bool      `json:"served_units_truncated,omitempty"`
	RelatedUnits            []UnitRef `json:"related_units,omitempty"`
}

// SearchQuery filters units. An empty Scopes means every unit workbook.
type SearchQuery struct {
	Query    string
	Scopes   []string
	Parent   string
	Province string
	Type     string
	Limit    int
	Offset   int
}

// NIFQuery finds the units that publish a tax number.
type NIFQuery struct {
	NIF    string
	Scopes []string
	Limit  int
	Offset int
}

// UnitsResult is a page of units.
type UnitsResult struct {
	Page
	Scopes []string `json:"scopes"`
	Units  []Unit   `json:"units"`
	Meta
}

// GetResult holds exactly one of Unit or Office.
type GetResult struct {
	Unit   *Unit   `json:"unit,omitempty"`
	Office *Office `json:"office,omitempty"`
	Meta
}

// TreeQuery selects a unit and one page of its direct children.
type TreeQuery struct {
	Code   string
	Limit  int
	Offset int
}

// TreeNode is a short unit reference inside a tree.
type TreeNode struct {
	Code           string  `json:"code"`
	Name           string  `json:"name"`
	HierarchyLevel *int    `json:"hierarchy_level"`
	EntityTypeCode *string `json:"entity_type_code"`
	StatusCode     *string `json:"status_code"`
}

// Children is one page of the units that depend directly on another one.
type Children struct {
	Page
	Units []TreeNode `json:"units"`
}

// TreeResult shows a unit between its ancestors (root first) and its direct children.
type TreeResult struct {
	Unit              Unit       `json:"unit"`
	Ancestors         []TreeNode `json:"ancestors"`
	AncestorsComplete bool       `json:"ancestors_complete"`
	Children          Children   `json:"children"`
	Meta
}

// OfficesQuery filters one office list. Province and Community need the SIR list.
type OfficesQuery struct {
	Query     string
	Scope     string
	Province  string
	Community string
	Unit      string
	SIROnly   bool
	Limit     int
	Offset    int
}

// OfficesResult is a page of offices.
type OfficesResult struct {
	Page
	Scope   string   `json:"scope"`
	Offices []Office `json:"offices"`
	Meta
}

// DatasetsQuery optionally selects workbooks to download for their date and row count.
type DatasetsQuery struct{ Scopes []string }

// Dataset is one official workbook found on the downloads page.
type Dataset struct {
	Scope       *string `json:"scope"`
	Kind        string  `json:"kind"`
	File        string  `json:"file"`
	ElementID   string  `json:"element_id"`
	URL         string  `json:"url"`
	DatasetDate *string `json:"dataset_date"`
	Rows        *int    `json:"rows"`
}

// DatasetsResult lists the workbooks that are published now.
type DatasetsResult struct {
	Datasets []Dataset `json:"datasets"`
	Meta
}

// ValidationError reports invalid user input or configuration.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// NotFoundError reports a code that no published workbook contains.
type NotFoundError struct{ Message string }

func (e *NotFoundError) Error() string { return e.Message }

// UpstreamError reports a network, HTTP, or format failure.
type UpstreamError struct {
	StatusCode int
	Message    string
	RetryAfter string
	Blocked    bool
}

func (e *UpstreamError) Error() string { return e.Message }

// formatError reports an upstream body that does not have the expected structure.
type formatError struct{ msg string }

func (e *formatError) Error() string { return e.msg }
