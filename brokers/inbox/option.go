package inbox

// Option configures an Inbox.
type Option func(*Inbox)

// WithConfig sets the config, best made from DefaultConfig, and skips the config
// section.
func WithConfig(c Config) Option {
	return func(i *Inbox) { i.cfg, i.cfgSet = c, true }
}
