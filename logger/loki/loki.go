// Package loki sends the logs of the process to Grafana Loki over its HTTP
// push API:
//
//	a.Register(loki.New(), db) // section log.sinks.loki
//
// A line is the JSON of the record. The labels are service, env, level and
// those of the config; query the rest with the json parser:
//
//	{service="orders", level="error"} | json | request_id="..."
//
// See package sink for the queue, the retries and the shutdown.
package loki

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

// Name is the module name and the key of its section under log.sinks.
const Name = "loki"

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
	labels map[string]string // of every stream, without level
	client *http.Client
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
	s.labels = map[string]string{}
	appCfg, _ := app.ConfigFromContext(ctx)
	if appCfg.Name != "" {
		s.labels["service"] = appCfg.Name
	}
	if appCfg.Environment != "" {
		s.labels["env"] = appCfg.Environment
	}
	maps.Copy(s.labels, s.cfg.Labels)
	s.client = &http.Client{Timeout: s.cfg.Timeout, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	return s.cfg.Config, nil
}

// stream is a set of labels with its lines, each a pair of the time in
// nanoseconds and the text.
type stream struct {
	Labels map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

// Send pushes the entries in one request: all of them are accepted, or none.
func (s *sender) Send(ctx context.Context, entries []sink.Entry) (int, error) {
	body, err := json.Marshal(map[string]any{"streams": s.streams(entries)})
	if err != nil {
		return 0, fmt.Errorf("%w: %w", sink.ErrRejected, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.cfg.URL, "/")+"/loki/api/v1/push", bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", sink.ErrRejected, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.TenantID != "" {
		req.Header.Set("X-Scope-OrgID", s.cfg.TenantID)
	}
	if s.cfg.Username != "" {
		req.SetBasicAuth(s.cfg.Username, s.cfg.Password.Reveal())
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("push: %w", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 512)) // Loki says why it refused
	switch {
	case resp.StatusCode < 300:
		return len(entries), nil
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return 0, fmt.Errorf("push: %s: %s", resp.Status, bytes.TrimSpace(answer))
	default:
		return 0, fmt.Errorf("push: %w: %s: %s", sink.ErrRejected, resp.Status, bytes.TrimSpace(answer))
	}
}

// streams groups the entries by level, the only label that differs.
func (s *sender) streams(entries []sink.Entry) []*stream {
	var streams []*stream
	byLevel := map[string]*stream{}
	for _, e := range entries {
		level := strings.ToLower(e.Level.String())
		st := byLevel[level]
		if st == nil {
			labels := maps.Clone(s.labels)
			labels["level"] = level
			st = &stream{Labels: labels}
			byLevel[level] = st
			streams = append(streams, st)
		}
		st.Values = append(st.Values, [2]string{strconv.FormatInt(e.Time.UnixNano(), 10), string(e.Line)})
	}
	return streams
}

func (s *sender) Close() error {
	s.client.CloseIdleConnections()
	return nil
}
