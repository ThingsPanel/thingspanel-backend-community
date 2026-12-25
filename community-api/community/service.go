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
type Service struct{ runtime *host.Runtime }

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
	runtime, err := host.Start(cfg, buildVersion)
	if err != nil {
		return nil, err
	}
	if len(runtime.Routes()) != len(operations) {
		runtime.Close()
		return nil, fmt.Errorf("community route inventory mismatch")
	}
	for _, op := range runtime.Routes() {
		if !operations[op.Method+" "+op.Path] {
			runtime.Close()
			return nil, fmt.Errorf("missing Encore operation %s %s", op.Method, op.Path)
		}
	}
	return &Service{runtime: runtime}, nil
}

func (s *Service) Shutdown(_ context.Context) { s.runtime.Close() }

func (s *Service) execute(pattern string, w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(pattern, "/*suffix") {
		s.runtime.ServeHTTP(w, r)
		return
	}
	for _, p := range encore.CurrentRequest().PathParams {
		value := p.Value
		if strings.HasSuffix(pattern, "*"+p.Name) {
			value = "/" + strings.TrimPrefix(value, "/")
		}
		r.SetPathValue(p.Name, value)
	}
	s.runtime.Dispatch(pattern, w, r)
}
