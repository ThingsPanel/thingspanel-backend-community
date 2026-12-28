package community

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"project/pkg/endpoint"
)

// Entry is a single Encore raw path. Only entries with conflicting literal
// and parameter siblings need a sub-mux. Each entry owns its own operations.
type Entry struct {
	Path, Methods string
	ops           []endpoint.Operation
	Subtree       bool
}

// Plan is shared by the generator and startup. The fingerprint covers the
// complete ordered mapping, including operations behind collapsed paths.
func Plan(ops []endpoint.Operation) ([]Entry, string) {
	type branch struct{ literal, param bool }
	children := make(map[string]branch)
	for _, op := range ops {
		parts := strings.Split(op.Path, "/")
		for i := 1; i < len(parts); i++ {
			key := op.Method + " " + strings.Join(parts[:i], "/")
			b := children[key]
			if strings.HasPrefix(parts[i], ":") {
				b.param = true
			} else {
				b.literal = true
			}
			children[key] = b
		}
	}
	byPath := make(map[string]*Entry)
	seen := make(map[string]bool)
	var paths []string
	for _, op := range ops {
		key := op.Method + " " + op.Path
		if seen[key] {
			panic("duplicate operation " + key)
		}
		seen[key] = true
		exposed := op.Path
		parts := strings.Split(op.Path, "/")
		for i := 1; i < len(parts); i++ {
			prefix := strings.Join(parts[:i], "/")
			b := children[op.Method+" "+prefix]
			if b.literal && b.param {
				exposed = prefix + "/*suffix"
				break
			}
		}
		if byPath[exposed] == nil {
			paths = append(paths, exposed)
			byPath[exposed] = &Entry{Path: exposed, Subtree: exposed != op.Path}
		}
		e := byPath[exposed]
		e.ops = append(e.ops, op)
	}
	slices.Sort(paths)
	out := make([]Entry, 0, len(paths))
	hash := sha256.New()
	for _, path := range paths {
		e := byPath[path]
		slices.SortFunc(e.ops, func(a, b endpoint.Operation) int {
			if a.Path != b.Path {
				return strings.Compare(a.Path, b.Path)
			}
			return strings.Compare(a.Method, b.Method)
		})
		var verbs []string
		for _, op := range e.ops {
			fmt.Fprintln(hash, path, op.Method, op.Path)
			if !slices.Contains(verbs, op.Method) {
				verbs = append(verbs, op.Method)
			}
		}
		e.Methods = strings.Join(verbs, ",")
		out = append(out, *e)
	}
	return out, fmt.Sprintf("%x", hash.Sum(nil))
}

// Bind runs once, before a generated index can be used by any request.
func Bind(ops []endpoint.Operation, expected string) ([]http.HandlerFunc, error) {
	entries, signature := Plan(ops)
	if signature != expected {
		return nil, fmt.Errorf("community routes changed: run go run ./cmd/community-routes and rebuild")
	}
	for _, op := range ops {
		if op.Serve == nil {
			return nil, fmt.Errorf("no handler for %s %s", op.Method, op.Path)
		}
	}
	handlers := make([]http.HandlerFunc, len(entries))
	for i, e := range entries {
		if e.Subtree {
			handlers[i] = endpoint.Match(e.ops)
			continue
		}
		// A raw path may serve several verbs with different permissions.
		if len(e.ops) == 1 {
			handlers[i] = e.ops[0].Serve
			continue
		}
		verbs := make(map[string]http.HandlerFunc, len(e.ops))
		for _, op := range e.ops {
			verbs[op.Method] = op.Serve
		}
		handlers[i] = func(w http.ResponseWriter, r *http.Request) {
			if serve := verbs[r.Method]; serve != nil {
				serve(w, r)
				return
			}
			http.NotFound(w, r)
		}
	}
	return handlers, nil
}
