package bootstrap

import "tabcommerce.io/jobs/internal/svc"

// NewConfig reads the process configuration and refuses a half-configured media host.
func NewConfig() (svc.Config, error) {
	cfg, err := svc.NewConfig()
	if err == nil {
		err = validateMedia()
	}
	return cfg, err
}
