package community

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"encore.dev"
	host "project/pkg/community"
)

//encore:service
type Service struct {
	runtime        *host.Runtime
	currentRequest func() *encore.Request
}

// Deployment verifies the immutable build before switching the singleton.
func init() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(buildVersion)
		os.Exit(0)
	}
}

func initService() (*Service, error) {
	cfg := os.Getenv("TP_COMMUNITY_CONFIG_FILE")
	if cfg == "" {
		cfg = "configs/conf.yml"
	}
	runtime, err := host.Start(cfg, buildVersion, routeSignature)
	if err != nil {
		return nil, err
	}
	return &Service{runtime: runtime, currentRequest: encore.CurrentRequest}, nil
}

func (s *Service) Shutdown(_ context.Context) { s.runtime.Close() }

// The framework has already matched these parameters. Keep the leading
// slash expected by file, Swagger and northbound wildcard handlers.
func (s *Service) pathParams(r *http.Request, wildcard string) {
	for _, p := range s.currentRequest().PathParams {
		value := p.Value
		if p.Name == wildcard {
			value = "/" + strings.TrimPrefix(value, "/")
		}
		r.SetPathValue(p.Name, value)
	}
}
