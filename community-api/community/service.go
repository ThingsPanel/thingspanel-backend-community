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

// matchedPathParameter keeps the native service dependency on Encore’s request
// metadata behind a function, rather than exposing Encore runtime types in its
// service fields (the Encore app parser cannot resolve those runtime types).
type matchedPathParameter struct {
	Name  string
	Value string
}

//encore:service
type Service struct {
	runtime           *host.Runtime
	currentPathParams func() []matchedPathParameter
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
	return &Service{runtime: runtime, currentPathParams: currentPathParams}, nil
}

func currentPathParams() []matchedPathParameter {
	params := encore.CurrentRequest().PathParams
	matched := make([]matchedPathParameter, 0, len(params))
	for _, p := range params {
		matched = append(matched, matchedPathParameter{Name: p.Name, Value: p.Value})
	}
	return matched
}

func (s *Service) Shutdown(_ context.Context) { s.runtime.Close() }

// The framework has already matched these parameters. Keep the leading
// slash expected by file, Swagger and northbound wildcard handlers.
func (s *Service) pathParams(r *http.Request, wildcard string) {
	for _, p := range s.currentPathParams() {
		value := p.Value
		if p.Name == wildcard {
			value = "/" + strings.TrimPrefix(value, "/")
		}
		r.SetPathValue(p.Name, value)
	}
}
