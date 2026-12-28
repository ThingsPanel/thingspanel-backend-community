package endpoint

import (
	"net/http"
	"path"
	"sort"
	"strings"
)

// HTTPHandler is for the standalone listener and isolated HTTP tests.
func (g *Scope) HTTPHandler() http.Handler { return Match(g.Operations()) }

// Match compiles only the supplied operations. Encore needs this exclusively
// for ambiguous subtrees such as bundles/install/:id and bundles/:key/precheck.
func Match(ops []Operation) http.HandlerFunc {
	// Group crossing patterns by segment shape. Go's ServeMux rejects them
	// in a single mux. Prefer a literal at the first differing segment.
	type group struct {
		method, shape string
	}
	muxes := make(map[group]*http.ServeMux)
	var order []group
	for _, op := range ops {
		parts := strings.Split(op.Path, "/")
		shape := make([]byte, len(parts))
		var wildcard string
		for i, v := range parts {
			if strings.HasPrefix(v, ":") {
				shape[i] = 1
				parts[i] = "{" + v[1:] + "}"
			} else if strings.HasPrefix(v, "*") {
				shape[i] = 2
				wildcard = v[1:]
				parts[i] = "{" + wildcard + "...}"
			}
		}
		key := group{op.Method, string(shape)}
		if muxes[key] == nil {
			order = append(order, key)
			muxes[key] = http.NewServeMux()
		}
		serve := op.Serve
		if wildcard != "" {
			serve = func(w http.ResponseWriter, r *http.Request) {
				r.SetPathValue(wildcard, "/"+r.PathValue(wildcard))
				op.Serve(w, r)
			}
		}
		muxes[key].HandleFunc(strings.Join(parts, "/"), serve)
	}
	sort.Slice(order, func(i, j int) bool { return order[i].shape < order[j].shape })
	methods := make(map[string][]*http.ServeMux)
	for _, k := range order {
		methods[k.method] = append(methods[k.method], muxes[k])
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if path.Clean(r.URL.Path) != strings.TrimSuffix(r.URL.Path, "/") && r.URL.Path != "/" {
			http.Error(w, "invalid path", 400)
			return
		}
		for _, mux := range methods[r.Method] {
			if _, pattern := mux.Handler(r); pattern != "" {
				mux.ServeHTTP(w, r)
				return
			}
		}
		http.NotFound(w, r)
	}
}
