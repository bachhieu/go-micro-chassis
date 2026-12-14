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
		Level:  "info",
		Format: "json",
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
