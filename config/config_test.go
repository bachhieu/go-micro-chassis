package config_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

type httpConfig struct {
	Addr        string        `koanf:"addr" validate:"required"`
	ReadTimeout time.Duration `koanf:"read_timeout" validate:"gt=0"`
	Hosts       []string      `koanf:"hosts"`
}

func defaultHTTP() httpConfig {
	return httpConfig{Addr: ":8080", ReadTimeout: 5 * time.Second}
}

type sqlClient struct {
	DSN      string `koanf:"dsn" validate:"required"`
	MaxConns int    `koanf:"max_conns" validate:"gte=1"`
}

type sqlSection struct {
	Clients map[string]sqlClient `koanf:"clients" validate:"dive"`
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func environ(vars ...string) config.Option {
	return config.WithEnviron(func() []string { return vars })
}

func mustNew(t *testing.T, opts ...config.Option) *config.Config {
	t.Helper()
	c, err := config.New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestUnmarshalKeyKeepsStructDefaults(t *testing.T) {
	t.Parallel()

	c := mustNew(t)
	cfg := defaultHTTP()
	if err := c.UnmarshalKey("http", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.ReadTimeout != 5*time.Second || cfg.Hosts != nil {
		t.Fatalf("cfg = %+v, want struct defaults", cfg)
	}
}

// library stands for the config struct of another library.
type library struct {
	ReadTimeout time.Duration     `json:"read_timeout"`
	BodyLimit   int               `json:"body_limit"`
	Suffixes    map[string]string `json:"suffixes"`
	Methods     []string          `json:"methods"`
	Proxy       struct {
		Proxies  []string `json:"proxies"`
		Loopback bool     `json:"loopback"`
	} `json:"proxy"`
	Encode    func() string `json:"-"`
	Validator any           // no tag, holds a struct
}

func TestUnmarshalWithTag(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{
		"lib.read_timeout":  "7s",
		"lib.suffixes.br":   ".b",
		"lib.methods":       []string{"GET"},
		"lib.proxy.proxies": []string{"10.0.0.1"},
		"misspelled.read":   "7s",
	}))
	validator := &struct{ Name string }{"orders"}
	in := library{
		ReadTimeout: time.Second,
		BodyLimit:   10,
		Suffixes:    map[string]string{"gzip": ".gz"},
		Methods:     []string{"POST", "PUT"},
		Encode:      func() string { return "kept" },
		Validator:   validator,
	}
	in.Proxy.Loopback = true
	out := in
	if err := c.UnmarshalWithTag("lib", "json", &out); err != nil {
		t.Fatalf("UnmarshalWithTag: %v", err)
	}

	if out.ReadTimeout != 7*time.Second || !slices.Equal(out.Methods, []string{"GET"}) ||
		!slices.Equal(out.Proxy.Proxies, []string{"10.0.0.1"}) || !maps.Equal(out.Suffixes, map[string]string{"br": ".b"}) {
		t.Errorf("out = %+v, want the values of the section", out)
	}
	if out.BodyLimit != 10 || !out.Proxy.Loopback {
		t.Errorf("out = %+v, want the defaults the section does not set", out)
	}
	if out.Encode == nil || out.Encode() != "kept" || out.Validator != any(validator) {
		t.Errorf("out = %+v, want the fields a file cannot set", out)
	}
	if !maps.Equal(in.Suffixes, map[string]string{"gzip": ".gz"}) || in.Methods[0] != "POST" {
		t.Errorf("the defaults changed: %+v", in)
	}

	if err := c.UnmarshalWithTag("misspelled", "json", &out); err == nil || !strings.Contains(err.Error(), "read") {
		t.Errorf("unknown key: error = %v, want one that names it", err)
	}
}

func TestPrecedence(t *testing.T) {
	t.Parallel()

	yamlFile := writeFile(t, "base.yaml", `
http:
  addr: ":7000"
  read_timeout: 10s
log:
  level: info
`)
	jsonFile := writeFile(t, "override.json", `{"http": {"addr": ":7100"}}`)

	c := mustNew(t,
		// Option order must not matter: overrides first, defaults last.
		config.WithOverrides(map[string]any{"log.level": "debug"}),
		config.WithEnv("APP"),
		environ("APP_HTTP__ADDR=:9000", "OTHER_X=ignored"),
		config.WithFile(yamlFile),
		config.WithFile(jsonFile),
		config.WithDefaults(map[string]any{"log.format": "json", "log.level": "warn"}),
	)

	cfg := defaultHTTP()
	if err := c.UnmarshalKey("http", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}

	checks := []struct {
		field string
		got   any
		want  any
	}{
		{"http.read_timeout (yaml over struct default)", cfg.ReadTimeout, 10 * time.Second},
		{"http.addr (env over json over yaml)", cfg.Addr, ":9000"},
		{"log.level (override over file over WithDefaults)", c.GetString("log.level"), "debug"},
		{"log.format (WithDefaults)", c.GetString("log.format"), "json"},
	}
	for _, ch := range checks {
		if ch.got != ch.want {
			t.Errorf("%s = %v, want %v", ch.field, ch.got, ch.want)
		}
	}
}

func TestWithDefaultsBeatStructDefaults(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithDefaults(map[string]any{"http.addr": ":1111"}))
	cfg := defaultHTTP()
	if err := c.UnmarshalKey("http", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}
	if cfg.Addr != ":1111" {
		t.Fatalf("http.addr = %q, want :1111", cfg.Addr)
	}
}

func TestEnvNestedKeysWithUnderscore(t *testing.T) {
	t.Parallel()

	c := mustNew(t,
		config.WithEnv("app"), // prefix is case-insensitive
		environ(
			"APP_SQL__CLIENTS__MASTER_1__DSN=postgres://master",
			"APP_SQL__CLIENTS__MASTER_1__MAX_CONNS=20",
			"APP_HTTP__HOSTS=a.example,b.example",
			"APP_DEBUG=true",
			"APP_HTTP__READ_TIMEOUT=3s",
		),
	)

	var sql sqlSection
	if err := c.UnmarshalKey("sql", &sql); err != nil {
		t.Fatalf("UnmarshalKey sql: %v", err)
	}
	got, ok := sql.Clients["master_1"]
	if !ok || got.DSN != "postgres://master" || got.MaxConns != 20 {
		t.Fatalf("sql.clients.master_1 = %+v (present %v)", got, ok)
	}

	if got := strings.Join(c.GetStringSlice("http.hosts"), "|"); got != "a.example|b.example" {
		t.Errorf("GetStringSlice(http.hosts) = %q", got)
	}
	if !c.GetBool("debug") {
		t.Error("GetBool(debug) = false, want true")
	}
	if got := c.GetInt("sql.clients.master_1.max_conns"); got != 20 {
		t.Errorf("GetInt = %d, want 20", got)
	}
	if got := c.GetDuration("http.read_timeout"); got != 3*time.Second {
		t.Errorf("GetDuration = %v, want 3s", got)
	}
}

func TestGetters(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{
		"s":        "text",
		"i":        42,
		"f":        1.5,
		"b":        true,
		"d":        "250ms",
		"list":     []string{"x", "y"},
		"labels.a": "1",
		"labels.b": "2",
	}))

	if c.GetString("s") != "text" || c.GetInt("i") != 42 || c.GetInt64("i") != 42 ||
		c.GetFloat64("f") != 1.5 || !c.GetBool("b") || c.GetDuration("d") != 250*time.Millisecond {
		t.Fatal("scalar getters returned unexpected values")
	}
	if got := strings.Join(c.GetStringSlice("list"), ","); got != "x,y" {
		t.Errorf("GetStringSlice = %q", got)
	}
	if m := c.GetStringMap("labels"); m["a"] != "1" || m["b"] != "2" {
		t.Errorf("GetStringMap = %v", m)
	}
	if !c.Exists("labels.a") || c.Exists("missing") {
		t.Error("Exists mismatch")
	}
	if c.GetString("missing") != "" || c.GetInt("missing") != 0 {
		t.Error("missing keys must return zero values")
	}
	if len(c.Keys()) != 8 {
		t.Errorf("Keys = %v, want 8 keys", c.Keys())
	}
}

func TestUnmarshalWholeConfig(t *testing.T) {
	t.Parallel()

	type all struct {
		HTTP httpConfig `koanf:"http"`
		Name string     `koanf:"name"`
	}
	c := mustNew(t, config.WithOverrides(map[string]any{"name": "svc", "http.addr": ":1"}))

	cfg := all{HTTP: defaultHTTP()}
	if err := c.UnmarshalKey("", &cfg); err != nil {
		t.Fatalf("UnmarshalKey(\"\"): %v", err)
	}
	if cfg.Name != "svc" || cfg.HTTP.Addr != ":1" || cfg.HTTP.ReadTimeout != 5*time.Second {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestStrictUnknownKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts []config.Option
	}{
		{"file", []config.Option{config.WithFile(writeFile(t, "c.yaml", "http:\n  adrr: x\n"))}},
		{"env", []config.Option{config.WithEnv("APP"), environ("APP_HTTP__ADRR=:1")}},
		{"override", []config.Option{config.WithOverrides(map[string]any{"http.nope": 1})}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := defaultHTTP()
			if err := mustNew(t, tt.opts...).UnmarshalKey("http", &cfg); err == nil {
				t.Fatal("UnmarshalKey succeeded with an unknown key, want error")
			}

			allowed := append(append([]config.Option{}, tt.opts...), config.WithAllowUnknownKeys())
			if err := mustNew(t, allowed...).UnmarshalKey("http", &cfg); err != nil {
				t.Fatalf("UnmarshalKey with WithAllowUnknownKeys: %v", err)
			}
		})
	}
}

func TestUnknownKeysOutsideSectionAreIgnored(t *testing.T) {
	t.Parallel()

	// Other modules' sections must not break this module's unmarshal.
	c := mustNew(t, config.WithOverrides(map[string]any{"redis.addr": "x", "http.addr": ":1"}))
	cfg := defaultHTTP()
	if err := c.UnmarshalKey("http", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}
}

func TestNewFileErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
	}{
		{"missing file", filepath.Join(t.TempDir(), "missing.yaml")},
		{"unsupported extension", writeFile(t, "c.toml", "name = 'x'")},
		{"invalid yaml", writeFile(t, "bad.yaml", "http: [unclosed")},
		{"invalid json", writeFile(t, "bad.json", "{")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := config.New(config.WithFile(tt.path)); err == nil {
				t.Fatal("New succeeded, want error")
			}
		})
	}
}

func TestUnmarshalKeyBadOut(t *testing.T) {
	t.Parallel()

	c := mustNew(t)
	var nilPtr *httpConfig
	for name, out := range map[string]any{
		"nil":            nil,
		"non-pointer":    defaultHTTP(),
		"nil pointer":    nilPtr,
		"pointer to int": new(int),
	} {
		if err := c.UnmarshalKey("http", out); err == nil {
			t.Errorf("%s: UnmarshalKey succeeded, want error", name)
		}
	}
}

func TestDecodeTypeErrorLeavesOutUntouched(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{"http.read_timeout": "soon", "http.addr": ":1"}))
	cfg := defaultHTTP()
	if err := c.UnmarshalKey("http", &cfg); err == nil {
		t.Fatal("UnmarshalKey succeeded with an invalid duration, want error")
	}
	if cfg.Addr != ":8080" || cfg.ReadTimeout != 5*time.Second {
		t.Fatalf("cfg changed on error: %+v", cfg)
	}
}

func TestTagValidation(t *testing.T) {
	t.Parallel()

	const secret = "postgres://user:s3cr3t@db"
	c := mustNew(t, config.WithOverrides(map[string]any{
		"sql.clients.master_1.dsn":       secret,
		"sql.clients.master_1.max_conns": 0,
		"http.addr":                      "",
	}))

	var sql sqlSection
	err := c.UnmarshalKey("sql", &sql)
	if !errors.Is(err, config.ErrValidation) {
		t.Fatalf("error = %v, want ErrValidation", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "sql.clients[master_1].max_conns: gte=1") || strings.Contains(msg, "s3cr3t") {
		t.Fatalf("unexpected error message: %q", msg)
	}

	cfg := defaultHTTP()
	err = c.UnmarshalKey("http", &cfg)
	if !errors.Is(err, config.ErrValidation) || !strings.Contains(err.Error(), "http.addr: required") {
		t.Fatalf("http error = %v", err)
	}
}

type crossField struct {
	Min int `koanf:"min"`
	Max int `koanf:"max"`
}

func (c crossField) Validate() error {
	if c.Min > c.Max {
		return errors.New("min must not exceed max")
	}
	return nil
}

type crossFieldPtr struct {
	Enabled bool   `koanf:"enabled"`
	URL     string `koanf:"url"`
}

func (c *crossFieldPtr) Validate() error {
	if c.Enabled && c.URL == "" {
		return errors.New("url is required when enabled")
	}
	return nil
}

func TestValidateMethod(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{"range.min": 5, "feature.enabled": true}))

	r := crossField{Min: 1, Max: 2}
	err := c.UnmarshalKey("range", &r)
	if !errors.Is(err, config.ErrValidation) || !strings.Contains(err.Error(), "range: min must not exceed max") {
		t.Fatalf("value receiver: error = %v", err)
	}

	var f crossFieldPtr
	err = c.UnmarshalKey("feature", &f)
	if !errors.Is(err, config.ErrValidation) || !strings.Contains(err.Error(), "url is required") {
		t.Fatalf("pointer receiver: error = %v", err)
	}

	var root crossField
	err = mustNew(t, config.WithOverrides(map[string]any{"min": 3})).UnmarshalKey("", &root)
	if !errors.Is(err, config.ErrValidation) {
		t.Fatalf("root validate: error = %v", err)
	}
}

func TestDefaultsAreNotMutated(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{"sql.clients.master_1.dsn": "overridden"}))
	defaults := map[string]sqlClient{"master_1": {DSN: "default", MaxConns: 1}}
	cfg := sqlSection{Clients: defaults}

	if err := c.UnmarshalKey("sql", &cfg); err != nil {
		t.Fatalf("UnmarshalKey: %v", err)
	}
	if cfg.Clients["master_1"].DSN != "overridden" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if defaults["master_1"].DSN != "default" {
		t.Fatalf("caller's defaults map was mutated: %+v", defaults)
	}
}

func TestUnmarshalKeyMapOfAny(t *testing.T) {
	t.Parallel()

	type nested struct {
		Free map[string]any `koanf:"free"`
	}
	type cfg struct {
		Free   map[string]any `koanf:"free"`
		Nested nested         `koanf:"nested"`
	}
	c, err := config.New(config.WithOverrides(map[string]any{
		"s.free.a":        1,
		"s.nested.free.b": map[string]any{"c": 2},
	}))
	if err != nil {
		t.Fatal(err)
	}

	var got cfg // nil maps by default
	if err := c.UnmarshalKey("s", &got); err != nil {
		t.Fatal(err)
	}
	want := cfg{Free: map[string]any{"a": 1}, Nested: nested{Free: map[string]any{"b": map[string]any{"c": 2}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// Defaults are completed by the section, and their own maps not mutated.
	free := map[string]any{"d": map[string]any{"e": 3}}
	got = cfg{Free: free, Nested: nested{Free: free}}
	if err := c.UnmarshalKey("s", &got); err != nil {
		t.Fatal(err)
	}
	want.Free["d"], want.Nested.Free["d"] = free["d"], free["d"]
	if !reflect.DeepEqual(got, want) {
		t.Errorf("with defaults: got %+v, want %+v", got, want)
	}
	if len(free) != 1 {
		t.Errorf("the default map was mutated: %v", free)
	}
}

func TestGetDefaults(t *testing.T) {
	t.Parallel()

	c := mustNew(t, config.WithOverrides(map[string]any{
		"s": "", "i": 0, "f": 0.0, "b": false, "d": "0s", // set to zero: the default must not win
	}))
	if c.GetString("s", "x") != "" || c.GetInt("i", 5) != 0 || c.GetInt64("i", 5) != 0 ||
		c.GetFloat64("f", 5) != 0 || c.GetBool("b", true) || c.GetDuration("d", time.Second) != 0 {
		t.Error("a default replaced a value that is set")
	}
	if c.GetString("no", "x") != "x" || c.GetInt("no", 5) != 5 || c.GetInt64("no", 5) != 5 ||
		c.GetFloat64("no", 5) != 5 || !c.GetBool("no", true) || c.GetDuration("no", time.Second) != time.Second {
		t.Error("a key that is not set did not give the default")
	}
}
