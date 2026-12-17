// Package limits is nested in the config of package service.
package limits

// Config limits a service.
type Config struct {
	Max int `koanf:"max" validate:"gte=1"`
}
