module tabcommerce.io/starter

go 1.26.0

require (
	tabcommerce.io/domain v0.0.0
	tabcommerce.io/platform v0.0.0
	tabcommerce.io/themeproto v0.0.0
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/net v0.57.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	gopkg.in/yaml.v2 v2.4.0 // indirect
)

replace tabcommerce.io/themeproto => ../themeproto

replace tabcommerce.io/domain => ../domain

replace tabcommerce.io/platform => ../platform
