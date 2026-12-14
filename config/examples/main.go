// Command examples loads service.yaml with the config package and logs it.
//
//	go run ./config/examples
package main

import (
	"log"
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
	DSN      string `koanf:"dsn" validate:"required"`
	MaxConns int    `koanf:"max_conns" validate:"gte=1"`
}

// SQLConfig is the "sql" section.
type SQLConfig struct {
	Clients map[string]SQLClient `koanf:"clients" validate:"dive"`
}

func main() {
	config.MustInit(
		config.WithFile("config/examples/service.yaml"),
		config.WithEnv("APP"), // e.g. APP_HTTP__ADDR=:9090
	)

	httpCfg := HTTPConfig{Addr: ":8080", ReadTimeout: 5 * time.Second} // defaults
	if err := config.UnmarshalKey("http", &httpCfg); err != nil {
		log.Fatal(err)
	}
	log.Printf("http: %+v", httpCfg)

	var sqlCfg SQLConfig
	if err := config.UnmarshalKey("sql", &sqlCfg); err != nil {
		log.Fatal(err)
	}
	log.Printf("sql: %+v", sqlCfg)

	log.Printf("log.level: %s", config.GetString("log.level"))
}
