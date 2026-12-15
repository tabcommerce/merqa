package main

import (
	"context"
	"log"

	"tabcommerce.io/jobs/internal/bootstrap"
)

func main() {
	if err := bootstrap.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
