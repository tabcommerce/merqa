package customdata

import "encoding/json"

type CDDefinition struct {
	ID                 string          `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision           string          `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt          string          `json:"created_at"`
	UpdatedAt          string          `json:"updated_at"`
	Type               string          `json:"type" pattern:"^[a-z][a-z0-9_]{0,63}$"`
	Name               string          `json:"name" minLength:"1" maxLength:"160"`
	Description        string          `json:"description" maxLength:"65536"`
	DisplayNameFieldID *string         `json:"display_name_field_id"`
	StorefrontAccess   string          `json:"storefront_access" enum:"none,public_read"`
	Translatable       bool            `json:"translatable"`
	OnlineStore        bool            `json:"online_store"`
	SchemaState        string          `json:"schema_state" enum:"ready,validating"`
	PendingChange      json.RawMessage `json:"pending_change"`
}

type CDFieldDefinitionValidations struct {
	Min       *string  `json:"min,omitempty"`
	Max       *string  `json:"max,omitempty"`
	MinLength *int     `json:"min_length,omitempty" minimum:"0"`
	MaxLength *int     `json:"max_length,omitempty" minimum:"0"`
	Choices   []string `json:"choices,omitempty" maxItems:"100"`
	ListMin   *int     `json:"list_min,omitempty" minimum:"0" maximum:"100"`
	ListMax   *int     `json:"list_max,omitempty" minimum:"0" maximum:"100"`
	MimeTypes []string `json:"mime_types,omitempty" maxItems:"100"`
	ScaleMin  *string  `json:"scale_min,omitempty"`
	ScaleMax  *string  `json:"scale_max,omitempty"`
}

type CDFieldDefinition struct {
	CopyToOrder         bool                         `json:"copy_to_order,omitempty"`
	Application         *FieldApplication            `json:"application,omitempty"`
	ID                  string                       `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision            string                       `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt           string                       `json:"created_at"`
	UpdatedAt           string                       `json:"updated_at"`
	OwnerType           string                       `json:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order,metaobject"`
	OwnerDefinitionID   string                       `json:"owner_definition_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Namespace           string                       `json:"namespace" pattern:"^(|[a-z][a-z0-9_]{0,63})$" maxLength:"64"`
	Key                 string                       `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$" maxLength:"64"`
	Name                string                       `json:"name" minLength:"1" maxLength:"160"`
	Description         string                       `json:"description" maxLength:"65536"`
	Position            *int                         `json:"position" nullable:"true" minimum:"0" maximum:"65535"`
	ValueType           string                       `json:"value_type"`
	IsList              bool                         `json:"is_list"`
	Required            bool                         `json:"required"`
	Public              bool                         `json:"public"`
	Validations         CDFieldDefinitionValidations `json:"validations"`
	TargetDefinitionIDS []string                     `json:"target_definition_ids" maxItems:"16"`
	Filterable          bool                         `json:"filterable"`
	CollectionCondition bool                         `json:"collection_condition" doc:"Use in smart collection conditions (custom-data-filters.md)"`
	Sortable            bool                         `json:"sortable" enum:"false"`
	Searchable          bool                         `json:"searchable" enum:"false"`
	Translatable        bool                         `json:"translatable"`
	MarketLocalizable   bool                         `json:"market_localizable"`
	IndexState          string                       `json:"index_state" enum:"disabled,building,ready,failed"`
	IndexGeneration     string                       `json:"index_generation" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDEntrySummary struct {
	SwatchHex   string `json:"swatch_hex,omitempty"`
	SwatchImage string `json:"swatch_image,omitempty"`

	ID             string  `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision       string  `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	DefinitionID   string  `json:"definition_id" pattern:"^[1-9][0-9]{0,18}$"`
	Handle         string  `json:"handle"`
	Status         string  `json:"status" enum:"draft,active"`
	DisplayName    string  `json:"display_name"`
	TemplateSuffix string  `json:"template_suffix"`
	DeletedAt      *string `json:"deleted_at"`
}

type CDReferenceEdge struct {
	SourceKind        string `json:"source_kind" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order,metaobject"`
	SourceID          string `json:"source_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	FieldDefinitionID string `json:"field_definition_id" pattern:"^[1-9][0-9]{0,18}$"`
	ContextID         string `json:"context_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Position          int    `json:"position"`
	TargetKind        string `json:"target_kind" enum:"product,variant,collection,page,article,file,customer,order,shop,metaobject"`
	TargetID          string `json:"target_id" pattern:"^[1-9][0-9]{0,18}$"`
}

type CDTypeCapability struct {
	ValueType           string   `json:"value_type"`
	Supported           bool     `json:"supported"`
	ListAllowed         bool     `json:"list_allowed"`
	ValidationKeys      []string `json:"validation_keys"`
	Units               []string `json:"units"`
	ReferenceKind       *string  `json:"reference_kind"`
	Editor              *string  `json:"editor"`
	LiquidValue         *string  `json:"liquid_value"`
	FilterOperators     []string `json:"filter_operators"`
	CollectionOperators []string `json:"collection_operators" doc:"Smart collection condition operators for this type; empty means not eligible"`
	Sortable            bool     `json:"sortable"`
	Translatable        bool     `json:"translatable"`
	MarketLocalizable   bool     `json:"market_localizable"`
}

type CDTypesResultLimits struct {
	Fields                    int `json:"fields"`
	ListItems                 int `json:"list_items"`
	Operations                int `json:"operations"`
	DocumentBytes             int `json:"document_bytes"`
	SchemaValidationDocuments int `json:"schema_validation_documents"`
}

type CDContextMarket struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Locales  []string `json:"locales"`
	Currency string   `json:"currency"`
}
type CDFieldDefinitionCapability struct {
	ValueTypes   []string `json:"value_types"`
	CreateFields []string `json:"create_fields"`
	UpdateFields []string `json:"update_fields"`
	Deletable    bool     `json:"deletable"`
}

type CDTypesResult struct {
	ProductOptionReferences bool                                   `json:"product_option_references,omitempty"`
	FieldDefinitions        map[string]CDFieldDefinitionCapability `json:"field_definitions,omitempty" doc:"Field definition constraints by owner type. A missing entry supplies no owner-specific capability information."`
	SourceLocale            string                                 `json:"source_locale"`
	Markets                 []CDContextMarket                      `json:"markets"`
	ContractVersion         string                                 `json:"contract_version" enum:"1"`
	Types                   []CDTypeCapability                     `json:"types"`
	Limits                  CDTypesResultLimits                    `json:"limits"`
	SchemaRevision          string                                 `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDDefinitionsGetResult struct {
	Fields             []CDFieldDefinition `json:"fields"`
	ID                 string              `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision           string              `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt          string              `json:"created_at"`
	UpdatedAt          string              `json:"updated_at"`
	Type               string              `json:"type" pattern:"^[a-z][a-z0-9_]{0,63}$"`
	Name               string              `json:"name" minLength:"1" maxLength:"160"`
	Description        string              `json:"description" maxLength:"65536"`
	DisplayNameFieldID *string             `json:"display_name_field_id"`
	StorefrontAccess   string              `json:"storefront_access" enum:"none,public_read"`
	Translatable       bool                `json:"translatable"`
	OnlineStore        bool                `json:"online_store"`
	SchemaState        string              `json:"schema_state" enum:"ready,validating"`
	PendingChange      json.RawMessage     `json:"pending_change"`
	SchemaRevision     string              `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDDefinitionsDeleteResult struct {
	ID             string `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Deleted        bool   `json:"deleted" enum:"true"`
	SchemaRevision string `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDDefinitionsListResultPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}

type CDDefinitionsListResult struct {
	Nodes          []CDDefinition                  `json:"nodes"`
	PageInfo       CDDefinitionsListResultPageInfo `json:"page_info"`
	SchemaRevision string                          `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDFieldsGetResultValidations struct {
	Min       *string  `json:"min,omitempty"`
	Max       *string  `json:"max,omitempty"`
	MinLength *int     `json:"min_length,omitempty" minimum:"0"`
	MaxLength *int     `json:"max_length,omitempty" minimum:"0"`
	Choices   []string `json:"choices,omitempty" maxItems:"100"`
	ListMin   *int     `json:"list_min,omitempty" minimum:"0" maximum:"100"`
	ListMax   *int     `json:"list_max,omitempty" minimum:"0" maximum:"100"`
	MimeTypes []string `json:"mime_types,omitempty" maxItems:"100"`
	ScaleMin  *string  `json:"scale_min,omitempty"`
	ScaleMax  *string  `json:"scale_max,omitempty"`
}

type CDFieldsGetResult struct {
	CopyToOrder         bool                         `json:"copy_to_order,omitempty"`
	Application         *FieldApplication            `json:"application,omitempty"`
	ID                  string                       `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision            string                       `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt           string                       `json:"created_at"`
	UpdatedAt           string                       `json:"updated_at"`
	OwnerType           string                       `json:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order,metaobject"`
	OwnerDefinitionID   string                       `json:"owner_definition_id" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Namespace           string                       `json:"namespace" pattern:"^(|[a-z][a-z0-9_]{0,63})$" maxLength:"64"`
	Key                 string                       `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$" maxLength:"64"`
	Name                string                       `json:"name" minLength:"1" maxLength:"160"`
	Description         string                       `json:"description" maxLength:"65536"`
	Position            *int                         `json:"position" nullable:"true" minimum:"0" maximum:"65535"`
	ValueType           string                       `json:"value_type"`
	IsList              bool                         `json:"is_list"`
	Required            bool                         `json:"required"`
	Public              bool                         `json:"public"`
	Validations         CDFieldsGetResultValidations `json:"validations"`
	TargetDefinitionIDS []string                     `json:"target_definition_ids" maxItems:"16"`
	Filterable          bool                         `json:"filterable"`
	CollectionCondition bool                         `json:"collection_condition" doc:"Use in smart collection conditions (custom-data-filters.md)"`
	Sortable            bool                         `json:"sortable" enum:"false"`
	Searchable          bool                         `json:"searchable" enum:"false"`
	Translatable        bool                         `json:"translatable"`
	MarketLocalizable   bool                         `json:"market_localizable"`
	IndexState          string                       `json:"index_state" enum:"disabled,building,ready,failed"`
	IndexGeneration     string                       `json:"index_generation" pattern:"^(0|[1-9][0-9]{0,18})$"`
	SchemaRevision      string                       `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDFieldsDeleteResult struct {
	ID             string `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Deleted        bool   `json:"deleted" enum:"true"`
	SchemaRevision string `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDFieldsListResultPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}

type CDFieldsListResult struct {
	Nodes          []CDFieldDefinition        `json:"nodes"`
	PageInfo       CDFieldsListResultPageInfo `json:"page_info"`
	SchemaRevision string                     `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDEntriesGetResultReferenceIssuesItem struct {
	Code string `json:"code"`
	Path string `json:"path"`
}

type CDEntriesGetResult struct {
	ID              string                                  `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision        string                                  `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	CreatedAt       string                                  `json:"created_at"`
	UpdatedAt       string                                  `json:"updated_at"`
	DefinitionID    string                                  `json:"definition_id" pattern:"^[1-9][0-9]{0,18}$"`
	Handle          string                                  `json:"handle"`
	Status          string                                  `json:"status" enum:"draft,active"`
	Values          map[string]json.RawMessage              `json:"values"`
	DisplayName     string                                  `json:"display_name"`
	TemplateSuffix  string                                  `json:"template_suffix"`
	SEO             map[string]json.RawMessage              `json:"seo"`
	DeletedAt       *string                                 `json:"deleted_at"`
	ReferenceIssues []CDEntriesGetResultReferenceIssuesItem `json:"reference_issues,omitempty"`
	SchemaRevision  string                                  `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDEntriesDeleteResult struct {
	ID             string `json:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Revision       string `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Status         string `json:"status" enum:"deleted"`
	SchemaRevision string `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDEntriesListResultPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}

type CDEntriesListResult struct {
	Nodes          []CDEntrySummary            `json:"nodes"`
	PageInfo       CDEntriesListResultPageInfo `json:"page_info"`
	SchemaRevision string                      `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDMetafieldsGetResultReferenceIssuesItem struct {
	Code string `json:"code"`
	Path string `json:"path"`
}

type CDMetafieldsGetResult struct {
	ID              *string                                    `json:"id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	Revision        string                                     `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	EditToken       string                                     `json:"edit_token,omitempty" doc:"Opaque edit precondition for an enrolled customer document"`
	CreatedAt       *string                                    `json:"created_at,omitempty"`
	UpdatedAt       *string                                    `json:"updated_at,omitempty"`
	OwnerType       string                                     `json:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order"`
	OwnerID         string                                     `json:"owner_id" pattern:"^(0|[1-9][0-9]{0,18}|[a-z][a-z0-9-]{0,31})$"`
	Values          map[string]map[string]json.RawMessage      `json:"values"`
	ReferenceIssues []CDMetafieldsGetResultReferenceIssuesItem `json:"reference_issues,omitempty"`
	SchemaRevision  string                                     `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDReferencesResultPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}

type CDReferencesResult struct {
	Nodes          []CDReferenceEdge          `json:"nodes"`
	PageInfo       CDReferencesResultPageInfo `json:"page_info"`
	Coverage       string                     `json:"coverage" enum:"merchant_custom_data"`
	SchemaRevision string                     `json:"schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDDefinitionsCreateRequest struct {
	Fields                 []CDDefinitionFieldInput `json:"fields,omitempty" maxItems:"100"`
	DisplayNameFieldKey    *string                  `json:"display_name_field_key,omitempty" pattern:"^(|[a-z][a-z0-9_]{0,63})$"`
	IdempotencyKey         string                   `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string                   `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Type                   string                   `json:"type" pattern:"^[a-z][a-z0-9_]{0,63}$"`
	Name                   string                   `json:"name" minLength:"1" maxLength:"160"`
	Description            *string                  `json:"description,omitempty" maxLength:"65535"`
	DisplayNameFieldID     json.RawMessage          `json:"display_name_field_id,omitempty" required:"false"`
	StorefrontAccess       *string                  `json:"storefront_access,omitempty" enum:"none,public_read"`
	Translatable           *bool                    `json:"translatable,omitempty"`
	OnlineStore            *bool                    `json:"online_store,omitempty"`
}

type CDDefinitionsUpdateRequest struct {
	Fields                 []CDDefinitionFieldInput `json:"fields,omitempty" maxItems:"100"`
	DisplayNameFieldKey    *string                  `json:"display_name_field_key,omitempty" pattern:"^(|[a-z][a-z0-9_]{0,63})$"`
	IdempotencyKey         string                   `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string                   `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string                   `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Name                   *string                  `json:"name,omitempty" minLength:"1" maxLength:"160"`
	Description            *string                  `json:"description,omitempty" maxLength:"65535"`
	DisplayNameFieldID     json.RawMessage          `json:"display_name_field_id,omitempty" required:"false"`
	StorefrontAccess       *string                  `json:"storefront_access,omitempty" enum:"none,public_read"`
	Translatable           *bool                    `json:"translatable,omitempty"`
	OnlineStore            *bool                    `json:"online_store,omitempty"`
}

type CDDefinitionsDeleteRequest struct {
	IdempotencyKey         string `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDFieldsCreateRequestValidations struct {
	Min       *string  `json:"min,omitempty"`
	Max       *string  `json:"max,omitempty"`
	MinLength *int     `json:"min_length,omitempty" minimum:"0"`
	MaxLength *int     `json:"max_length,omitempty" minimum:"0"`
	Choices   []string `json:"choices,omitempty" maxItems:"100"`
	ListMin   *int     `json:"list_min,omitempty" minimum:"0" maximum:"100"`
	ListMax   *int     `json:"list_max,omitempty" minimum:"0" maximum:"100"`
	MimeTypes []string `json:"mime_types,omitempty" maxItems:"100"`
	ScaleMin  *string  `json:"scale_min,omitempty"`
	ScaleMax  *string  `json:"scale_max,omitempty"`
}

type CDDefinitionFieldInput struct {
	ID                  *string                          `json:"id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	ExpectedRevision    *string                          `json:"expected_revision,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Key                 string                           `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$" maxLength:"64"`
	Name                string                           `json:"name" minLength:"1" maxLength:"160"`
	Description         *string                          `json:"description,omitempty" maxLength:"65535"`
	ValueType           string                           `json:"value_type" enum:"antenna_gain,area,article_reference,blog_reference,company_reference,image_reference,video_reference,choice_list,email,battery_charge_capacity,battery_energy_capacity,boolean,capacitance,collection_reference,color,concentration,customer_reference,data_storage_capacity,data_transfer_rate,date,date_time,dimension,display_density,distance,duration,electric_current,electrical_resistance,energy,file_reference,frequency,id,illuminance,inductance,json,language,link,luminous_flux,mass_flow_rate,metaobject_reference,mixed_reference,money,multi_line_text_field,number_decimal,number_integer,order_reference,page_reference,power,pressure,product_reference,rating,resolution,rich_text_field,rotational_speed,single_line_text_field,sound_level,speed,temperature,thermal_power,url,variant_reference,voltage,volume,volumetric_flow_rate,weight"`
	IsList              *bool                            `json:"is_list,omitempty"`
	Required            *bool                            `json:"required,omitempty"`
	Public              *bool                            `json:"public,omitempty"`
	Validations         CDFieldsCreateRequestValidations `json:"validations,omitempty"`
	TargetDefinitionIDS []string                         `json:"target_definition_ids,omitempty" maxItems:"16"`
	Filterable          *bool                            `json:"filterable,omitempty" enum:"false"`
	Sortable            *bool                            `json:"sortable,omitempty" enum:"false"`
	Searchable          *bool                            `json:"searchable,omitempty" enum:"false"`
	Translatable        *bool                            `json:"translatable,omitempty"`
	MarketLocalizable   *bool                            `json:"market_localizable,omitempty"`
}

type CDFieldsCreateRequest struct {
	CopyToOrder            bool                             `json:"copy_to_order,omitempty"`
	IdempotencyKey         string                           `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string                           `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	OwnerType              string                           `json:"owner_type" enum:"product,variant,collection,page,article,file,customer,order,shop,location,transfer,market,blog,company,company_location,draft_order,metaobject"`
	OwnerDefinitionID      *string                          `json:"owner_definition_id,omitempty" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Namespace              *string                          `json:"namespace,omitempty" pattern:"^(|[a-z][a-z0-9_]{0,63})$" maxLength:"64"`
	Key                    string                           `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$" maxLength:"64"`
	Name                   string                           `json:"name" minLength:"1" maxLength:"160"`
	Description            *string                          `json:"description,omitempty" maxLength:"65535"`
	Position               *int                             `json:"position,omitempty" nullable:"true" minimum:"0" maximum:"65535"`
	ValueType              string                           `json:"value_type" enum:"antenna_gain,area,article_reference,blog_reference,company_reference,image_reference,video_reference,choice_list,email,battery_charge_capacity,battery_energy_capacity,boolean,capacitance,collection_reference,color,concentration,customer_reference,data_storage_capacity,data_transfer_rate,date,date_time,dimension,display_density,distance,duration,electric_current,electrical_resistance,energy,file_reference,frequency,id,illuminance,inductance,json,language,link,luminous_flux,mass_flow_rate,metaobject_reference,mixed_reference,money,multi_line_text_field,number_decimal,number_integer,order_reference,page_reference,power,pressure,product_reference,rating,resolution,rich_text_field,rotational_speed,single_line_text_field,sound_level,speed,temperature,thermal_power,url,variant_reference,voltage,volume,volumetric_flow_rate,weight"`
	IsList                 *bool                            `json:"is_list,omitempty"`
	Required               *bool                            `json:"required,omitempty"`
	Public                 *bool                            `json:"public,omitempty"`
	Validations            CDFieldsCreateRequestValidations `json:"validations,omitempty"`
	TargetDefinitionIDS    []string                         `json:"target_definition_ids,omitempty" maxItems:"16"`
	Filterable             *bool                            `json:"filterable,omitempty"`
	CollectionCondition    *bool                            `json:"collection_condition,omitempty" doc:"Use in smart collection conditions: scalar product/variant single-line text, integer, decimal, rating or boolean fields only; refused while a collection uses the field"`
	Sortable               *bool                            `json:"sortable,omitempty" enum:"false"`
	Searchable             *bool                            `json:"searchable,omitempty" enum:"false"`
	Translatable           *bool                            `json:"translatable,omitempty"`
	MarketLocalizable      *bool                            `json:"market_localizable,omitempty"`
}

type CDFieldsUpdateRequestValidations struct {
	Min       *string  `json:"min,omitempty"`
	Max       *string  `json:"max,omitempty"`
	MinLength *int     `json:"min_length,omitempty" minimum:"0"`
	MaxLength *int     `json:"max_length,omitempty" minimum:"0"`
	Choices   []string `json:"choices,omitempty" maxItems:"100"`
	ListMin   *int     `json:"list_min,omitempty" minimum:"0" maximum:"100"`
	ListMax   *int     `json:"list_max,omitempty" minimum:"0" maximum:"100"`
	MimeTypes []string `json:"mime_types,omitempty" maxItems:"100"`
	ScaleMin  *string  `json:"scale_min,omitempty"`
	ScaleMax  *string  `json:"scale_max,omitempty"`
}

type CDFieldsUpdateRequest struct {
	CopyToOrder            *bool                            `json:"copy_to_order,omitempty"`
	IdempotencyKey         string                           `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string                           `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string                           `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Name                   *string                          `json:"name,omitempty" minLength:"1" maxLength:"160"`
	Description            *string                          `json:"description,omitempty" maxLength:"65535"`
	Position               *int                             `json:"position,omitempty" nullable:"true" minimum:"0" maximum:"65535"`
	Required               *bool                            `json:"required,omitempty"`
	Public                 *bool                            `json:"public,omitempty"`
	Validations            CDFieldsUpdateRequestValidations `json:"validations,omitempty"`
	TargetDefinitionIDS    []string                         `json:"target_definition_ids,omitempty" maxItems:"16"`
	Filterable             *bool                            `json:"filterable,omitempty"`
	CollectionCondition    *bool                            `json:"collection_condition,omitempty" doc:"Use in smart collection conditions: scalar product/variant single-line text, integer, decimal, rating or boolean fields only; refused while a collection uses the field"`
	Sortable               *bool                            `json:"sortable,omitempty" enum:"false"`
	Searchable             *bool                            `json:"searchable,omitempty" enum:"false"`
	Translatable           *bool                            `json:"translatable,omitempty"`
	MarketLocalizable      *bool                            `json:"market_localizable,omitempty"`
}

type CDFieldsDeleteRequest struct {
	IdempotencyKey         string `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDPageSEO struct {
	Title       string `json:"title,omitempty" maxLength:"255"`
	Description string `json:"description,omitempty" maxLength:"1000"`
}
type CDEntriesCreateRequest struct {
	TemplateSuffix         *string       `json:"template_suffix,omitempty" pattern:"^(|[a-z0-9_-]{1,100})$"`
	SEO                    *CDPageSEO    `json:"seo,omitempty"`
	IdempotencyKey         string        `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string        `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	DefinitionID           string        `json:"definition_id" pattern:"^[1-9][0-9]{0,18}$"`
	Handle                 string        `json:"handle" pattern:"^[a-z0-9][a-z0-9_-]{0,99}$"`
	Status                 *string       `json:"status,omitempty" enum:"draft,active"`
	Operations             []CDOperation `json:"operations,omitempty" maxItems:"100"`
}

type CDEntriesUpdateRequest struct {
	TemplateSuffix         *string       `json:"template_suffix,omitempty" pattern:"^(|[a-z0-9_-]{1,100})$"`
	SEO                    *CDPageSEO    `json:"seo,omitempty"`
	IdempotencyKey         string        `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string        `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string        `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Handle                 *string       `json:"handle,omitempty" pattern:"^[a-z0-9][a-z0-9_-]{0,99}$"`
	Status                 *string       `json:"status,omitempty" enum:"draft,active"`
	Operations             []CDOperation `json:"operations,omitempty" maxItems:"100"`
}

type CDEntriesDeleteRequest struct {
	IdempotencyKey         string `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
}

type CDMetafieldsPatchRequest struct {
	IdempotencyKey         string        `json:"idempotency_key" pattern:"^[A-Za-z0-9_.:-]{1,100}$" minLength:"1" maxLength:"100"`
	ExpectedSchemaRevision string        `json:"expected_schema_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	ExpectedRevision       string        `json:"expected_revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	EditToken              string        `json:"edit_token,omitempty" maxLength:"43" doc:"Required for customer and market writes; echo the token from the document read"`
	Operations             []CDOperation `json:"operations" maxItems:"100"`
}

// CDOperation preserves set(null), set(false), empty arrays and unset as distinct commands.
// Bridge validates the type-dependent value, namespace and conditional value presence.
type CDOperation struct {
	Op        string          `json:"op" enum:"set,unset"`
	Namespace *string         `json:"namespace,omitempty" pattern:"^(|[a-z][a-z0-9_]{0,63})$"`
	Key       string          `json:"key" pattern:"^[a-z][a-z0-9_]{0,63}$"`
	Value     json.RawMessage `json:"value,omitempty" required:"false" doc:"Required for set (including JSON null); forbidden for unset. Value shape follows the field definition and type catalogue. A product number_integer or number_decimal field takes its decimal string or a JSON number (180, 2.5); a number is stored as the string of its exact text and validated as that string."`
}

// Reindex is a versioned, idempotent field command.
type CDFieldsReindexRequest CDFieldsDeleteRequest

type FieldApplication struct {
	Name             string `json:"name"`
	ClientID         string `json:"client_id"`
	MerchantEditable bool   `json:"merchant_editable"`
	PurgeAt          string `json:"purge_at,omitempty"`
}
