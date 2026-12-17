package logger

import "errors"

// DefaultSection is the config section Init reads when no section is given.
const DefaultSection = "log"

// Config is the logger's config section (by convention "log").
type Config struct {
	// Level is the minimum level: debug, info, warn or error.
	Level string `koanf:"level" validate:"oneof=debug info warn error"`
	// Format is json (production), text, or console (local development:
	// short time, colored level when stdout is a terminal).
	Format string `koanf:"format" validate:"oneof=json text console"`
	// AddSource adds the source file and line to every record.
	AddSource bool `koanf:"add_source"`
	// RedactKeys adds keys to the built-in sensitive key list. A key is
	// redacted when its name contains any listed word, case-insensitively.
	RedactKeys []string `koanf:"redact_keys"`
	// File optionally also writes logs to a rotating file.
	File FileConfig `koanf:"file"`
	// Sampling keeps one in N records of high-volume messages.
	Sampling SamplingConfig `koanf:"sampling"`
	// Context chooses which context attributes the console format shows.
	Context ContextConfig `koanf:"context"`
	// Sinks holds one section per module that also sends the logs to a log
	// server, such as logger/fluentd. Each reads its own; the logger only
	// accepts the key. It may hold passwords: do not log it.
	Sinks map[string]any `koanf:"sinks"`
}

// ContextConfig is the "context" part of the log section. It keeps the lines of
// the console format short: the json and text formats, the log file and the
// sinks always get every attribute.
//
// The context attributes are those that say where a record comes from: chassis,
// service, version, env and instance of the process, the trace and span ID, and
// what WithAttrs stored in the context.
type ContextConfig struct {
	// Enable shows all of them.
	Enable bool `koanf:"enable"`
	// Extend lists those shown when Enable is false, such as
	// [request_id, trace_id].
	Extend []string `koanf:"extend"`
}

// FileConfig configures the rotating log file. Logs always go to stdout;
// the file is an extra output with its own level and format, never colored.
type FileConfig struct {
	Enabled bool   `koanf:"enabled"`
	Path    string `koanf:"path"`
	// Level is the minimum level written to the file, independent of the
	// stdout level: debug, info, warn or error.
	Level string `koanf:"level" validate:"oneof=debug info warn error"`
	// Format is json or text, independent of the stdout format.
	Format     string `koanf:"format" validate:"oneof=json text"`
	MaxSizeMB  int    `koanf:"max_size_mb" validate:"gte=1"`
	MaxBackups int    `koanf:"max_backups" validate:"gte=0"`
	MaxAgeDays int    `koanf:"max_age_days" validate:"gte=0"`
	Compress   bool   `koanf:"compress"`
}

// SamplingConfig keeps one record in Every for the listed messages, such as
// access logs. Records at warn level or above are always kept.
type SamplingConfig struct {
	// Messages are the record messages to sample, e.g. "http request".
	Messages []string `koanf:"messages"`
	// Every keeps one record in Every; 0 or 1 keeps all.
	Every int `koanf:"every" validate:"gte=0"`
}

// DefaultConfig returns the defaults used by Init: info level, JSON to
// stdout, no file (when enabled: info level, JSON). The console format shows
// only request_id of the context attributes.
func DefaultConfig() Config {
	return Config{
		Level:   "info",
		Format:  "json",
		Context: ContextConfig{Extend: []string{"request_id"}},
		File: FileConfig{
			Level:      "info",
			Format:     "json",
			MaxSizeMB:  100,
			MaxBackups: 5,
			MaxAgeDays: 28,
		},
	}
}

// Validate checks rules the validate tags cannot express.
func (c Config) Validate() error {
	if c.File.Enabled && c.File.Path == "" {
		return errors.New("file.path is required when file.enabled is true")
	}
	return nil
}
