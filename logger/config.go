package logger

import "errors"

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
	// Context chooses which context attributes (WithAttrs, the OpenTelemetry span) the
	// console shows. The log file always gets all of them.
	Context ContextConfig `koanf:"context"`
}

// ContextConfig is the "context" part of the log section.
type ContextConfig struct {
	// Enable adds every context attribute to console records.
	Enable bool `koanf:"enable"`
	// Extend lists context attribute keys the console shows even when
	// Enable is false, e.g. [request_id, trace_id].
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

// DefaultConfig returns the defaults used by Init: info level, JSON to
// stdout, no file (when enabled: info level, JSON).
func DefaultConfig() Config {
	return Config{
		Level:   "info",
		Format:  "json",
		Context: ContextConfig{Enable: true},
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
