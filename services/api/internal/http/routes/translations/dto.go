package translations

import module "tabcommerce.io/api/internal/modules/translations"

type TranslationField struct {
	Fallback string  `json:"fallback,omitempty" doc:"The effective localized wording after clearing this override"`
	Field    string  `json:"field"`
	HTML     bool    `json:"html"`
	Source   string  `json:"source" doc:"The current text in the site language"`
	Value    *string `json:"value" doc:"The translation; null falls back to the source"`
	Outdated bool    `json:"outdated" doc:"The source changed after this translation was saved"`
}

type Translation struct {
	ObjectType string             `json:"object_type"`
	ObjectID   int64              `json:"object_id"`
	Locale     string             `json:"locale"`
	Version    string             `json:"version"`
	Fields     []TranslationField `json:"fields"`
}

// TranslationStatus is one object in the translation workspace.
type TranslationStatus struct {
	ObjectID   int64  `json:"object_id"`
	Title      string `json:"title" doc:"Source title"`
	Subtitle   string `json:"subtitle" doc:"Context such as the menu of a menu item"`
	Fields     int    `json:"fields" doc:"Fields with source text"`
	Translated int    `json:"translated" doc:"Of those, fields with a translation"`
	Outdated   bool   `json:"outdated" doc:"A translation's source changed since it was saved"`
}

type TranslationList struct {
	Items   []TranslationStatus `json:"items"`
	HasMore bool                `json:"has_more"`
}

type Export struct {
	CSV       string `json:"csv"`
	HasMore   bool   `json:"has_more"`
	Resources int    `json:"resources"`
}
type TransferChange struct {
	Field  string  `json:"field"`
	Source string  `json:"source"`
	Value  *string `json:"value"`
}
type TransferResult struct {
	ObjectType string           `json:"object_type"`
	ObjectID   int64            `json:"object_id"`
	Locale     string           `json:"locale"`
	Status     string           `json:"status"`
	Message    string           `json:"message"`
	Title      string           `json:"title,omitempty" doc:"Original title from the file's title row; absent when the file has none (image alt text)"`
	Changes    []TransferChange `json:"changes"`
}
type TransferResults struct {
	Items []TransferResult `json:"items"`
}

func translationDTO(v module.Translation) Translation {
	out := Translation{ObjectType: v.ObjectType, ObjectID: v.ObjectID, Locale: v.Locale, Version: v.Version, Fields: make([]TranslationField, len(v.Fields))}
	for i, f := range v.Fields {
		out.Fields[i] = TranslationField(f)
	}
	return out
}
func listDTO(v module.TranslationList) TranslationList {
	out := TranslationList{HasMore: v.HasMore, Items: make([]TranslationStatus, len(v.Items))}
	for i, item := range v.Items {
		out.Items[i] = TranslationStatus(item)
	}
	return out
}
func transferDTO(v module.TransferResults) TransferResults {
	out := TransferResults{Items: make([]TransferResult, len(v.Items))}
	for i, item := range v.Items {
		changes := make([]TransferChange, len(item.Changes))
		for j, c := range item.Changes {
			changes[j] = TransferChange(c)
		}
		out.Items[i] = TransferResult{ObjectType: item.ObjectType, ObjectID: item.ObjectID, Locale: item.Locale, Status: item.Status, Message: item.Message, Title: item.Title, Changes: changes}
	}
	return out
}
