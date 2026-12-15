package main

import (
	"context"
	"log"

	"tabcommerce.io/storefront/internal/bootstrap"
)

func main() {
	if err := bootstrap.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
