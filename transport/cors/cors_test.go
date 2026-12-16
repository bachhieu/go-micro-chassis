package cors

import (
	"maps"
	"testing"
)

const site = "https://admin.example.com"

func TestNew(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		cfg     Config
		off     bool
		wantErr bool
	}{
		"off by default":       {cfg: DefaultConfig(), off: true},
		"one origin":           {cfg: Config{AllowOrigins: []string{site}, AllowCredentials: true}},
		"port":                 {cfg: Config{AllowOrigins: []string{"http://localhost:3000"}}},
		"all":                  {cfg: Config{AllowOrigins: []string{"*"}}},
		"all with credentials": {cfg: Config{AllowOrigins: []string{"*"}, AllowCredentials: true}, wantErr: true},
		"trailing slash":       {cfg: Config{AllowOrigins: []string{site + "/"}}, wantErr: true},
		"no scheme":            {cfg: Config{AllowOrigins: []string{"admin.example.com"}}, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, err := New(tt.cfg)
			if (err != nil) != tt.wantErr || (p == nil) != (tt.off || tt.wantErr) {
				t.Errorf("New = %v, %v", p, err)
			}
		})
	}
}

func TestHeaders(t *testing.T) {
	t.Parallel()

	one, all := DefaultConfig(), DefaultConfig()
	one.AllowOrigins, one.AllowCredentials = []string{site}, true
	all.AllowOrigins = []string{"*"}
	nothing := map[string]string{"Vary": "Origin"}

	tests := map[string]struct {
		cfg       Config
		origin    string
		preflight bool
		want      map[string]string
	}{
		"same origin":  {cfg: one, want: nothing},
		"other origin": {cfg: one, origin: "https://evil.example", want: nothing},
		"request": {cfg: one, origin: site, want: map[string]string{
			"Vary": "Origin", "Access-Control-Allow-Origin": site, "Access-Control-Allow-Credentials": "true",
			"Access-Control-Expose-Headers": "X-Request-ID",
		}},
		"preflight": {cfg: all, origin: site, preflight: true, want: map[string]string{
			"Vary": "Origin", "Access-Control-Allow-Origin": "*",
			"Access-Control-Allow-Methods": "GET, POST, PUT, PATCH, DELETE",
			"Access-Control-Allow-Headers": "Authorization, Content-Type, X-Request-ID",
			"Access-Control-Max-Age":       "600",
		}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, err := New(tt.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Headers(tt.origin, tt.preflight); !maps.Equal(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}
