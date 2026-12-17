// Package fluentd sends the logs of the process to Fluentd or Fluent Bit,
// over the forward protocol:
//
//	a.Register(fluentd.New(), db) // section log.sinks.fluentd
//
// Use it where Fluentd cannot read stdout or the log file of the service. A
// record has the fields the json format prints. Fluentd does not acknowledge
// the records, so those on their way when the connection breaks may be lost.
//
// See package sink for the queue, the retries and the shutdown.
package fluentd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"

	"github.com/fluent/fluent-logger-golang/fluent"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

// Name is the module name and the key of its section under log.sinks.
const Name = "fluentd"

// New returns the module.
func New(opts ...Option) *sink.Sink {
	s := &sender{cfg: DefaultConfig()}
	for _, opt := range opts {
		opt(s)
	}
	return sink.New(Name, s)
}

type sender struct {
	cfg    Config
	cfgSet bool
	tag    string
	client *fluent.Fluent // nil until connected
}

func (s *sender) Init(ctx context.Context) (sink.Config, error) {
	if !s.cfgSet {
		if err := config.UnmarshalKey(sink.Section+"."+Name, &s.cfg); err != nil {
			return sink.Config{}, err //nolint:wrapcheck // names the section
		}
	}
	if err := s.cfg.Validate(); err != nil {
		return sink.Config{}, err
	}
	appCfg, _ := app.ConfigFromContext(ctx)
	s.tag = cmp.Or(s.cfg.Tag, appCfg.Name, "app")
	return s.cfg.Config, nil
}

// Send writes the entries one by one, connecting first if needed.
func (s *sender) Send(ctx context.Context, entries []sink.Entry) (int, error) {
	if s.client == nil {
		client, err := s.connect()
		if err != nil {
			return 0, fmt.Errorf("connect: %w", err)
		}
		s.client = client
	}
	for i, e := range entries {
		if err := ctx.Err(); err != nil {
			return i, err //nolint:wrapcheck // the shutdown deadline
		}
		fields, err := decode(e.Line)
		if err != nil {
			return i, fmt.Errorf("%w: %w", sink.ErrRejected, err)
		}
		// After a failed write the client connects again by itself.
		if err := s.client.PostWithTime(s.tag, e.Time, fields); err != nil {
			return i, fmt.Errorf("write: %w", err)
		}
	}
	return len(entries), nil
}

func (s *sender) connect() (*fluent.Fluent, error) {
	host, port, err := s.cfg.hostPort()
	if err != nil {
		return nil, err
	}
	network := "tcp"
	if s.cfg.TLS {
		network = "tls"
	}
	return fluent.New(fluent.Config{ //nolint:wrapcheck // wrapped by Send
		FluentNetwork:      network,
		FluentHost:         host,
		FluentPort:         port,
		Timeout:            s.cfg.Timeout,
		WriteTimeout:       s.cfg.Timeout,
		MaxRetry:           1, // the sink retries
		SubSecondPrecision: true,
	})
}

func (s *sender) Close() error {
	if s.client == nil {
		return nil
	}
	return s.client.Close() //nolint:wrapcheck // wrapped by the sink
}

// decode turns a JSON line into the map the client encodes.
func decode(line []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	var fields map[string]any
	if err := d.Decode(&fields); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	for k, v := range fields {
		fields[k] = numbers(v)
	}
	return fields, nil
}

// numbers replaces every json.Number in v, so an integer such as an order ID
// stays an integer.
func numbers(v any) any {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		f, _ := v.Float64()
		return f
	case map[string]any:
		for k := range v {
			v[k] = numbers(v[k])
		}
	case []any:
		for i := range v {
			v[i] = numbers(v[i])
		}
	}
	return v
}
