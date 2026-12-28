package dir3

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Column roles. A repeated name column (C_DNM_UD_ORGANICA appears up to four times) gets
// the role of the code column on its left plus nameOf.
const (
	nameOf = "/NAME"

	colUnit        = "C_ID_UD_ORGANICA"
	colParent      = "C_ID_DEP_UD_SUPERIOR"
	colRoot        = "C_ID_DEP_UD_PRINCIPAL"
	colEntity      = "C_ID_DEP_EDP_PRINCIPAL"
	colInEntity    = "B_SW_DEP_EDP_PRINCIPAL"
	colEntityType  = "C_ID_TIPO_ENT_PUBLICA"
	colLevel       = "C_ID_NIVEL_ADMON"
	colHierarchy   = "N_NIVEL_JERARQUICO"
	colStatus      = "C_ID_ESTADO"
	colNIF         = "NIF_CIF"
	colUnitDate    = "D_VIG_ALTA_OFICIAL"
	colDate        = "D_VIG_CREACION"
	colProvCode    = "C_ID_AMB_PROVINCIA"
	colProv        = "C_DESC_PROV"
	colContacts    = "CONTACTOS"
	colLoader      = "CARGADOR"
	colSimpleUnit  = "C_ID_UNIDAD"
	colResponsible = "C_ID_UNIDAD_RESPONSABLE"
	colOffice      = "C_ID_OFICINA"
	colOfficeDep   = "C_ID_DEP_OFICINA"
	colOfficeType  = "C_ID_TIPO_OFICINA"
	colSIR         = "B_SIR"

	colSIROffice     = "COD. OFICINA"
	colSIROfficeName = "DENOMINACION DE OFICINA"
	colSIRUnit       = "COD. UNIDAD/ENTIDAD"
	colSIRUnitName   = "DENOMINACION UNIDAD/ENTIDAD"
	colSIRLevel      = "NIVEL DE ADMINISTRACION"
	colSIRCommunity  = "COMUNIDAD AUTONOMA"
	colSIRProvince   = "PROVINCIA"

	// colFused marks the header that glues a name to the status column. The AGE invoicing
	// workbook publishes both values in one cell, such as "Autoridad Portuaria de AlicanteV".
	colFused = "FUSED_STATUS"
)

// tableAliasRe matches the SQL alias left in some headers, such as "EDP." or "UN.".
var tableAliasRe = regexp.MustCompile(`^[A-Z]{2,4}\.([A-Z])`)

var headerAliases = map[string]string{
	"C_ID_NIVEL_ADMINISTRACION": colLevel,
	"NIVEL DE AMINISTRACION":    colSIRLevel, // sic
}

func normalizeHeader(s string) string {
	s = strings.ToUpper(foldText(s))
	s = tableAliasRe.ReplaceAllString(s, "$1")
	if canon, ok := headerAliases[s]; ok {
		return canon
	}
	return s
}

// layout describes one kind of table by the roles that its header must or must not have.
type layout struct {
	key       string
	required  []string
	forbidden string
}

var (
	unitLayout     = layout{key: colUnit, required: []string{colUnit, colUnit + nameOf, colParent, colParent + nameOf, colRoot, colStatus}}
	simpleLayout   = layout{key: colSimpleUnit, required: []string{colSimpleUnit, colSimpleUnit + nameOf, colResponsible, colResponsible + nameOf, colStatus}}
	officeLayout   = layout{key: colOffice, required: []string{colOffice, colOffice + nameOf, colResponsible, colSIR, colStatus}}
	relationLayout = layout{key: colOffice, required: []string{colOffice, colUnit, colUnit + nameOf}, forbidden: colStatus}
	sirLayout      = layout{key: colSIROffice, required: []string{colSIROffice, colSIROfficeName, colSIRUnit, colSIRUnitName, colSIRLevel, colSIRCommunity, colSIRProvince}}
)

func layoutOf(kind string) layout {
	switch kind {
	case KindUnits:
		return unitLayout
	case KindEntities, KindInvoicing:
		return simpleLayout
	case KindSIR:
		return sirLayout
	}
	return officeLayout
}

// matchHeader returns the column of each role, or false when the row is not the header of
// the layout. Legend sheets list the same names vertically, so they never match.
func (l layout) matchHeader(cells []string) (map[string]int, bool) {
	cols := map[string]int{}
	previous := ""
	for i, cell := range cells {
		h := normalizeHeader(cell)
		if h == "" {
			continue
		}
		role := h
		if strings.HasPrefix(h, "C_DNM_") {
			if role = previous + nameOf; strings.HasSuffix(h, colStatus) {
				cols[colStatus], cols[colFused] = i, i
			}
		}
		if _, dup := cols[role]; dup {
			return nil, false
		}
		cols[role] = i
		previous = h
	}
	for _, r := range l.required {
		if _, ok := cols[r]; !ok {
			return nil, false
		}
	}
	if _, bad := cols[l.forbidden]; bad {
		return nil, false
	}
	return cols, true
}

// record gives access to one data row by role.
type record struct {
	cols  map[string]int
	cells []string
}

func (r record) get(role string) string {
	i, ok := r.cols[role]
	if !ok || i >= len(r.cells) {
		return ""
	}
	s := r.cells[i]
	fused, isFused := r.cols[colFused]
	if !isFused || i != fused {
		return s
	}
	name, status := splitFusedStatus(s)
	if role == colStatus {
		return status
	}
	return name
}

// splitFusedStatus separates "NameV". It leaves the text alone when the last letter is
// not a published status code.
func splitFusedStatus(s string) (name, status string) {
	if s == "" {
		return "", ""
	}
	last := s[len(s)-1:]
	if _, ok := statusNames[last]; !ok {
		return s, ""
	}
	return strings.TrimSpace(s[:len(s)-1]), last
}

func (r record) text(role string) *string {
	if s := r.get(role); s != "" {
		return &s
	}
	return nil
}

// date returns a date as published, or nil for the placeholders that mean "no date".
func (r record) date(role string) *string {
	switch r.get(role) {
	case "99/99/99", "99/99/9999":
		return nil
	}
	return r.text(role)
}

func (r record) flag(role string) *bool {
	switch r.get(role) {
	case "S":
		v := true
		return &v
	case "N":
		v := false
		return &v
	}
	return nil
}

// tableInfo reports what a scan read.
type tableInfo struct {
	rows     int
	bad      int // rows without a valid code in the key column
	fused    bool
	modified time.Time
	dated    bool
}

// scan streams every data row of the sheets whose header matches the layout.
func (wb *workbook) scan(ctx context.Context, l layout, fn func(record)) (tableInfo, error) {
	var info tableInfo
	found := false
	for _, sheet := range wb.sheets {
		var rec record
		seen := 0
		err := wb.rows(ctx, sheet.path, func(cells []string) error {
			if rec.cols == nil {
				if cols, ok := l.matchHeader(cells); ok {
					rec.cols = cols
				} else if seen++; seen >= maxHeaderRows {
					return errStopSheet
				}
				return nil
			}
			if len(cells) == 0 {
				return nil
			}
			rec.cells = cells
			if !codeRe.MatchString(rec.get(l.key)) {
				info.bad++
				return nil
			}
			info.rows++
			fn(rec)
			return nil
		})
		if err != nil {
			return info, err
		}
		if rec.cols == nil {
			continue
		}
		found = true
		if _, ok := rec.cols[colFused]; ok {
			info.fused = true
		}
		if t, ok := wb.modified(sheet.path); ok && t.After(info.modified) {
			info.modified, info.dated = t, true
		}
	}
	if !found {
		return info, &formatError{"no sheet has the expected columns"}
	}
	if info.rows == 0 {
		return info, &formatError{"the data sheet has no valid rows"}
	}
	return info, nil
}

// Names of the codes used inside the workbooks, from their catalogue sheets and from the
// official catalogue of public entity types.
var (
	statusNames     = map[string]string{"V": "Vigente", "E": "Extinguido", "A": "Anulado", "T": "Transitorio"}
	levelNames      = map[string]string{"1": "Administración del Estado", "2": "Administración Autonómica", "3": "Administración Local", "4": "Universidades", "5": "Otras Instituciones", "6": "Administración de Justicia"}
	officeTypeNames = map[string]string{"1": "General", "2": "Auxiliar"}
	entityTypeNames = map[string]string{
		"AE": "Agencia Estatal", "AG": "Otras Agrupaciones", "AI": "Autoridad administrativa independiente", "AM": "Area Metropolitana",
		"AP": "Autoridades Portuarias y Puertos del Estado", "AT": "Agencia Estatal de Administración Tributaria", "AY": "Ayuntamiento",
		"BE": "Banco de España", "CA": "Comunidad Autonoma", "CI": "Cabildo o Consell Insular", "CM": "Camara", "CN": "Centro Nacional de Inteligencia",
		"CO": "Comarca", "CP": "Colegio Profesional", "CS": "Consorcios", "DP": "Diputacion Provincial o Foral", "EE": "Entidad Publica Empresarial",
		"EG": "Entidades Gestoras y SSCC de la SS", "EM": "Entidad Local Menor", "EP": "Entidad de Derecho Publico", "FN": "Fundación",
		"FR": "Fondo de Reestructuración Ordenada Bancaria", "FS": "Fondos sin Personalidad Jurídica", "FU": "Fundación Estatal", "MC": "Mancomunidad",
		"MN": "Ministerio", "MU": "Mutuas de Accidentes de Trabajo y Enfermedades Prof. de la SS", "OA": "Organismo Autonomo",
		"OC": "Organismo Autónomo Comercial", "OD": "Organismos con Dotación Diferenciada PGE", "OV": "Organismo Autónomo Administrativo",
		"SM": "Sociedades Mercantiles y Asimiladas", "UN": "Universidad", "ZZ": "Sin Clasificar",
	}
)

func (r record) named(role string, names map[string]string) *string {
	if n, ok := names[r.get(role)]; ok {
		return &n
	}
	return nil
}

func unitFrom(r record, scope string) Unit {
	kind := kindOf(scope)
	u := Unit{
		Scope:                   scope,
		AdministrationLevelCode: r.text(colLevel),
		AdministrationLevel:     r.named(colLevel, levelNames),
		StatusCode:              r.text(colStatus),
		Status:                  r.named(colStatus, statusNames),
		NIF:                     r.text(colNIF),
	}
	if kind != KindUnits {
		u.Code, u.Name = r.get(colSimpleUnit), r.get(colSimpleUnit+nameOf)
		u.ResponsibleCode, u.ResponsibleName = r.text(colResponsible), r.text(colResponsible+nameOf)
		u.CreationDateRaw = r.date(colDate)
		switch scope {
		case "camaras":
			u.Kind = "chamber_of_commerce"
		case "gal":
			u.Kind = "local_action_group"
		default:
			u.Kind = "invoicing_unit"
		}
		return u
	}
	u.Kind = "organic_unit"
	u.Code, u.Name = r.get(colUnit), r.get(colUnit+nameOf)
	u.CreationDateRaw = r.date(colUnitDate)
	u.EntityTypeCode, u.EntityType = r.text(colEntityType), r.named(colEntityType, entityTypeNames)
	u.HierarchyLevel = hierarchyLevel(r)
	u.ParentCode, u.ParentName = r.text(colParent), r.text(colParent+nameOf)
	u.RootCode, u.RootName = r.text(colRoot), r.text(colRoot+nameOf)
	u.InPublicEntity = r.flag(colInEntity)
	u.PublicEntityCode, u.PublicEntityName = r.text(colEntity), r.text(colEntity+nameOf)
	u.ProvinceCode, u.Province = r.text(colProvCode), r.text(colProv)
	u.Contacts = r.text(colContacts)
	u.CaseFileLoader = r.flag(colLoader)
	return u
}

func hierarchyLevel(r record) *int {
	n, err := strconv.Atoi(r.get(colHierarchy))
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

func officeFrom(r record, scope string) Office {
	return Office{
		Code:                    r.get(colOffice),
		Name:                    r.get(colOffice + nameOf),
		Scope:                   scope,
		AdministrationLevelCode: r.text(colLevel),
		AdministrationLevel:     r.named(colLevel, levelNames),
		SIR:                     r.flag(colSIR),
		OfficeTypeCode:          r.text(colOfficeType),
		OfficeType:              r.named(colOfficeType, officeTypeNames),
		ResponsibleCode:         r.text(colResponsible),
		ResponsibleName:         r.text(colResponsible + nameOf),
		ParentOfficeCode:        r.text(colOfficeDep),
		ParentOfficeName:        r.text(colOfficeDep + nameOf),
		Registration:            r.flag("B_OFICINA_REGISTRO"),
		Information:             r.flag("B_OFICINA_INFORMACION"),
		Processing:              r.flag("B_OFICINA_TRAMITACION"),
		ElectronicRegistry:      r.flag("B_REG_ELECTRONICO"),
		StatusCode:              r.text(colStatus),
		Status:                  r.named(colStatus, statusNames),
		CreationDateRaw:         r.date(colDate),
	}
}
