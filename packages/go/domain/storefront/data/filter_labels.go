package data

import "strings"

// FilterLabel translates built-in discovery facets. Merchant-authored labels are kept verbatim.
func FilterLabel(locale, label string) string {
	lang, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(locale, "_", "-")), "-")
	if translated := filterLabels[lang][label]; translated != "" {
		return translated
	}
	return label
}

var filterLabels = map[string]map[string]string{
	"es": {"Price": "Precio", "Availability": "Disponibilidad", "Brand": "Marca", "Tag": "Etiqueta", "In stock": "En existencias", "Out of stock": "Agotado"},
	"fr": {"Price": "Prix", "Availability": "Disponibilité", "Brand": "Marque", "Tag": "Étiquette", "In stock": "En stock", "Out of stock": "En rupture de stock"},
	"de": {"Price": "Preis", "Availability": "Verfügbarkeit", "Brand": "Marke", "Tag": "Schlagwort", "In stock": "Auf Lager", "Out of stock": "Ausverkauft"},
	"zh": {"Price": "价格", "Availability": "库存状态", "Brand": "品牌", "Tag": "标签", "In stock": "有货", "Out of stock": "缺货"},
}
