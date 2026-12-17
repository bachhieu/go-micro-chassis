// Command examples loads service.yaml with the config package and logs it;
// the database password comes from a secret reference.
//
//	go run ./config/examples
package main

import (
	"flag"
	"log"
	"os"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// HTTPConfig is the "http" section.
type HTTPConfig struct {
	Addr        string        `koanf:"addr" validate:"required"`
	ReadTimeout time.Duration `koanf:"read_timeout" validate:"gt=0"`
}

// SQLClient is one entry of the "sql.clients" section.
type SQLClient struct {
	// DSN holds the password once resolved: a plain string is not
	// redacted, so it must not be logged.
	DSN string `koanf:"dsn" validate:"required"`
	// Password prints as [REDACTED]; Reveal returns it.
	Password config.Secret `koanf:"password" validate:"required"`
	MaxConns int           `koanf:"max_conns" validate:"gte=1"`
}

// SQLConfig is the "sql" section.
type SQLConfig struct {
	Clients map[string]SQLClient `koanf:"clients" validate:"dive"`
}

func main() {
	// The platform sets it (Kubernetes Secret, CI); set here so the
	// example runs.
	if os.Getenv("ORDERS_DB_PASSWORD") == "" {
		_ = os.Setenv("ORDERS_DB_PASSWORD", "example-only")
	}
	// The first read below loads the file.
	_ = flag.Set("config", "config/examples/service.yaml") // the default; --config wins

	httpCfg := HTTPConfig{Addr: ":8080", ReadTimeout: 5 * time.Second} // defaults
	if err := config.UnmarshalKey("http", &httpCfg); err != nil {
		log.Fatal(err)
	}
	log.Printf("http: %+v", httpCfg)

	var sqlCfg SQLConfig
	if err := config.UnmarshalKey("sql", &sqlCfg); err != nil {
		log.Fatal(err)
	}
	master := sqlCfg.Clients["master"]
	log.Printf("sql master: password=%v max_conns=%d", master.Password, master.MaxConns)
	log.Printf("sql master: password length %d", len(master.Password.Reveal()))

	log.Printf("log.level: %s", config.GetString("log.level"))
}
