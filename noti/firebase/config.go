package firebase

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// ClientConfig is the config of one client, noti.firebase.<name>.
type ClientConfig struct {
	// Credentials is the content of the service account key file (JSON) of the
	// Firebase project, usually ${file:/run/secrets/firebase.json}. Required.
	Credentials config.Secret `koanf:"credentials"`
	// Timeout bounds one call, the retries of the SDK included.
	Timeout time.Duration `koanf:"timeout"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: a timeout of 30s.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{Timeout: 30 * time.Second}
}

// Validate reports a config that cannot work. Its errors never quote the
// credentials.
func (c ClientConfig) Validate() error {
	var errs []error
	if err := validateCredentials(c.Credentials); err != nil {
		errs = append(errs, err)
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be > 0"))
	}
	return errors.Join(errs...)
}

func validateCredentials(s config.Secret) error {
	if s == "" {
		return errors.New("credentials is required")
	}
	var key struct {
		Type        string `json:"type"`
		ProjectID   string `json:"project_id"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
	}
	if err := json.Unmarshal([]byte(s.Reveal()), &key); err != nil {
		return errors.New("credentials must be the JSON content of a service account key, not its path")
	}
	if key.Type != "service_account" || key.ProjectID == "" || key.ClientEmail == "" || key.PrivateKey == "" {
		return errors.New("credentials must be a service account key, with type, project_id, client_email and private_key")
	}
	// The SDK reads the key when it sends the first message.
	block, _ := pem.Decode([]byte(key.PrivateKey))
	if block == nil {
		return errors.New("credentials: private_key is not in PEM format")
	}
	if _, err := x509.ParsePKCS8PrivateKey(block.Bytes); err != nil {
		return errors.New("credentials: private_key is not a PKCS #8 key")
	}
	return nil
}
