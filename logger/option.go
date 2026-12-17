package logger

import "io"

// Option configures New.
type Option func(*options)

type options struct {
	stdout io.Writer
	color  *bool
}

// WithStdout replaces os.Stdout as the console output. It is meant for tests.
func WithStdout(w io.Writer) Option {
	return func(o *options) { o.stdout = w }
}

// WithColor forces colors in the console format on or off. By default colors
// are on only when stdout is a terminal and NO_COLOR is not set.
func WithColor(on bool) Option {
	return func(o *options) { o.color = &on }
}
