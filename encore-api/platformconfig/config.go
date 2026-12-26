package platformconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// runtimeConfig explicitly references the existing Community database. It does
// not declare a new Encore-managed database or guess a resource mapping.
type runtimeConfig struct {
	GatewayRedisURL  string `json:"gatewayRedisURL,omitempty"`
	LabelsFile       string `json:"labelsFile,omitempty"`
	DatabaseURL      string `json:"databaseURL"`
	ExpectedDatabase string `json:"expectedDatabase"`
	Schema           string `json:"schema"`
	// Existing installations may still have this unused field. No HTTP request is made.
	DeprecatedAuthorizationBaseURL string `json:"authorizationBaseURL"`
	MessagesFile                   string `json:"messagesFile"`
}

func readConfig(path string) (runtimeConfig, error) {
	var config runtimeConfig
	if !filepath.IsAbs(path) {
		return config, fmt.Errorf("dictionary configuration requires an absolute file path")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 64*1024 {
		return config, fmt.Errorf("dictionary configuration is unavailable")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&config) != nil {
		return runtimeConfig{}, fmt.Errorf("dictionary configuration is invalid")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return runtimeConfig{}, fmt.Errorf("dictionary configuration has trailing content")
	}
	if strings.TrimSpace(config.DatabaseURL) == "" || strings.TrimSpace(config.ExpectedDatabase) == "" || config.Schema != "public" || !filepath.IsAbs(config.MessagesFile) {
		return runtimeConfig{}, fmt.Errorf("dictionary configuration is incomplete or unsupported")
	}
	return config, nil
}

func loadLabels(path string) (map[string]map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("login labels require an absolute file path")
	}
	b, err := os.ReadFile(path)
	var c struct {
		Messages map[string]map[string]string `yaml:"messages"`
	}
	if err != nil || len(b) > 1<<20 || yaml.Unmarshal(b, &c) != nil || len(c.Messages) == 0 {
		return nil, fmt.Errorf("login labels unavailable")
	}
	for key, m := range c.Messages {
		if m == nil {
			return nil, fmt.Errorf("invalid login labels")
		}
		if m["zh_CN"] == "" {
			m["zh_CN"] = key
		}
	}
	return c.Messages, nil
}
