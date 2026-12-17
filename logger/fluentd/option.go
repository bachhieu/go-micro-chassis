package fluentd

// Option configures the module.
type Option func(*sender)

// WithConfig sets the config, best made from DefaultConfig, and skips the
// config section.
func WithConfig(c Config) Option {
	return func(s *sender) { s.cfg, s.cfgSet = c, true }
}
