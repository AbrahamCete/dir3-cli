package dir3

import "strings"

// Territory names are written in several ways: the workbooks invert articles ("Coruña, A",
// "Rioja, La") and join two languages ("Araba/Álava"), while people type "A Coruña" or
// "Alava". Every spelling is reduced to the INE code.

// provinceNames lists the accepted spellings of each province by INE code.
var provinceNames = map[string]string{
	"01": "Araba/Álava", "02": "Albacete", "03": "Alacant/Alicante", "04": "Almería", "05": "Ávila", "06": "Badajoz",
	"07": "Illes Balears/Islas Baleares/Baleares/Balears", "08": "Barcelona", "09": "Burgos", "10": "Cáceres", "11": "Cádiz",
	"12": "Castelló/Castellón/Castellón de la Plana", "13": "Ciudad Real", "14": "Córdoba", "15": "A Coruña/La Coruña/Coruña",
	"16": "Cuenca", "17": "Girona/Gerona", "18": "Granada", "19": "Guadalajara", "20": "Gipuzkoa/Guipúzcoa", "21": "Huelva",
	"22": "Huesca", "23": "Jaén", "24": "León", "25": "Lleida/Lérida", "26": "La Rioja/Rioja", "27": "Lugo", "28": "Madrid",
	"29": "Málaga", "30": "Murcia", "31": "Navarra/Nafarroa", "32": "Ourense/Orense", "33": "Asturias", "34": "Palencia",
	"35": "Las Palmas/Palmas/Las Palmas de Gran Canaria", "36": "Pontevedra", "37": "Salamanca",
	"38": "Santa Cruz de Tenerife/Tenerife", "39": "Cantabria", "40": "Segovia", "41": "Sevilla", "42": "Soria", "43": "Tarragona",
	"44": "Teruel", "45": "Toledo", "46": "València/Valencia", "47": "Valladolid", "48": "Bizkaia/Vizcaya", "49": "Zamora",
	"50": "Zaragoza", "51": "Ceuta", "52": "Melilla",
}

// communityNames lists the accepted spellings of each autonomous community by INE code.
var communityNames = map[string]string{
	"01": "Andalucía", "02": "Aragón", "03": "Principado de Asturias/Asturias", "04": "Illes Balears/Islas Baleares/Baleares/Balears",
	"05": "Canarias/Islas Canarias", "06": "Cantabria", "07": "Castilla y León", "08": "Castilla-La Mancha", "09": "Cataluña/Catalunya",
	"10": "Comunitat Valenciana/Comunidad Valenciana/Valencia/València", "11": "Extremadura", "12": "Galicia/Galiza",
	"13": "Comunidad de Madrid/Madrid", "14": "Región de Murcia/Murcia", "15": "Comunidad Foral de Navarra/Navarra/Nafarroa",
	"16": "País Vasco/Euskadi", "17": "La Rioja/Rioja", "18": "Ciudad Autónoma de Ceuta/Ceuta", "19": "Ciudad Autónoma de Melilla/Melilla",
}

type territoryIndex map[string]string

func newTerritoryIndex(names map[string]string) territoryIndex {
	idx := territoryIndex{}
	for code, spellings := range names {
		idx[code] = code
		for _, s := range strings.Split(spellings, "/") {
			idx[foldSearch(s)] = code
		}
	}
	return idx
}

var (
	provinces   = newTerritoryIndex(provinceNames)
	communities = newTerritoryIndex(communityNames)
)

// code resolves a name in any known spelling. It tries joined names one by one and moves
// an inverted article back, so "Rioja, La" becomes "La Rioja".
func (idx territoryIndex) code(name string) (string, bool) {
	candidates := append([]string{name}, strings.Split(name, "/")...)
	for _, c := range candidates {
		if noun, article, ok := strings.Cut(c, ","); ok {
			c = article + " " + noun
		}
		if code, ok := idx[foldSearch(c)]; ok {
			return code, true
		}
	}
	return "", false
}

func parseTerritory(field, name string, idx territoryIndex) (string, error) {
	if name == "" {
		return "", nil
	}
	if err := validateText(field, name); err != nil {
		return "", err
	}
	code, ok := idx.code(name)
	if !ok {
		return "", &ValidationError{Message: field + " is not a known name or two-digit INE code (examples: \"A Coruña\", \"Coruña, A\", 15)"}
	}
	return code, nil
}
