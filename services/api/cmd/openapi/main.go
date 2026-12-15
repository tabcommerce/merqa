// Command openapi prints the Admin API OpenAPI document as YAML.
// scripts/openapi/export.mjs writes it to packages/contracts/openapi/.
package main

import (
	"flag"
	"fmt"
	"os"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/openapi"
)

func main() {
	asJSON := flag.Bool("json", false, "write JSON instead of YAML")
	public := flag.Bool("public", false, "write the independent integration API")
	flag.Parse()
	generate := bootstrap.GenerateOpenAPI
	if *asJSON {
		generate = bootstrap.GenerateOpenAPIJSON
	}
	if *public {
		generate = openapi.GeneratePublicYAML
	}
	spec, err := generate()
	if err != nil {
		fmt.Fprintf(os.Stderr, "generate OpenAPI: %v\n", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(spec); err != nil {
		fmt.Fprintf(os.Stderr, "write OpenAPI: %v\n", err)
		os.Exit(1)
	}
}
