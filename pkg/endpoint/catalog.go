package endpoint

import (
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
)

// Catalog records the middleware in force when each operation is declared.
// Production dispatch uses only the method and pattern selected by Encore.
// For paths where static and variable segments overlap, the Encore wildcard
// passes control to the standard library mux for a final, method-specific match.
type Catalog struct {
	*Scope
	operations map[string][]Handler
	once       sync.Once
	muxes      []*http.ServeMux
}
type Scope struct {
	owner    *Catalog
	prefix   string
	handlers []Handler
}
type Operation struct{ Method, Path string }

func NewCatalog() *Catalog {
	c := &Catalog{operations: make(map[string][]Handler)}
	c.Scope = &Scope{owner: c}
	return c
}
func (c *Catalog) Routes() []Operation {
	out := make([]Operation, 0, len(c.operations))
	for key := range c.operations {
		m, p, _ := strings.Cut(key, " ")
		out = append(out, Operation{m, p})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path == out[j].Path {
			return out[i].Method < out[j].Method
		}
		return out[i].Path < out[j].Path
	})
	return out
}
func (g *Scope) Use(h ...Handler) { g.handlers = append(g.handlers, h...) }
func (g *Scope) Group(p string, h ...Handler) *Scope {
	return &Scope{owner: g.owner, prefix: path.Join("/", g.prefix, p), handlers: append(append([]Handler{}, g.handlers...), h...)}
}
func (g *Scope) Handle(m, p string, h ...Handler) {
	pattern := path.Join("/", g.prefix, p)
	if strings.HasSuffix(p, "/") && pattern != "/" {
		pattern += "/"
	}
	k := m + " " + pattern
	if len(h) == 0 || g.owner.operations[k] != nil {
		panic("invalid operation " + k)
	}
	g.owner.operations[k] = append(append([]Handler{}, g.handlers...), h...)
}
func (g *Scope) GET(p string, h ...Handler)    { g.Handle("GET", p, h...) }
func (g *Scope) POST(p string, h ...Handler)   { g.Handle("POST", p, h...) }
func (g *Scope) PUT(p string, h ...Handler)    { g.Handle("PUT", p, h...) }
func (g *Scope) DELETE(p string, h ...Handler) { g.Handle("DELETE", p, h...) }
func (g *Scope) PATCH(p string, h ...Handler)  { g.Handle("PATCH", p, h...) }
func (g *Scope) Any(p string, h ...Handler) {
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "CONNECT", "TRACE"} {
		g.Handle(m, p, h...)
	}
}
func (g *Scope) StaticFile(p, file string) {
	for _, m := range []string{"GET", "HEAD"} {
		g.Handle(m, p, func(c *Call) { c.File(file) })
	}
}
func (c *Catalog) Dispatch(pattern string, w http.ResponseWriter, r *http.Request) {
	chain, ok := c.operations[r.Method+" "+pattern]
	if !ok {
		http.NotFound(w, r)
		return
	}
	call := NewCall(w, r)
	call.pattern = pattern
	call.chain = chain
	call.Next()
}
func (c *Catalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.once.Do(func() {
		// ServeMux rejects crossing patterns such as /install/:id and
		// /:bundle/precheck. Keep each segment shape in its own mux.
		// Literal segments take priority at the first differing position.
		groups := make(map[string]*http.ServeMux)
		var order []string
		for _, op := range c.Routes() {
			segs := strings.Split(op.Path, "/")
			var wildcard string
			shape := make([]byte, len(segs))
			for i, v := range segs {
				if strings.HasPrefix(v, ":") {
					shape[i] = 1
					segs[i] = "{" + v[1:] + "}"
				} else if strings.HasPrefix(v, "*") {
					shape[i] = 2
					wildcard = v[1:]
					segs[i] = "{" + wildcard + "...}"
				}
			}
			key := string(shape)
			if groups[key] == nil {
				order = append(order, key)
				groups[key] = http.NewServeMux()
			}
			groups[key].HandleFunc(op.Method+" "+strings.Join(segs, "/"), func(w http.ResponseWriter, r *http.Request) {
				if wildcard != "" {
					r.SetPathValue(wildcard, "/"+r.PathValue(wildcard))
				}
				c.Dispatch(op.Path, w, r)
			})
		}
		sort.Strings(order)
		for _, key := range order {
			c.muxes = append(c.muxes, groups[key])
		}
	})
	if path.Clean(r.URL.Path) != strings.TrimSuffix(r.URL.Path, "/") && r.URL.Path != "/" {
		http.Error(w, "invalid path", 400)
		return
	}
	for _, mux := range c.muxes {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
	}
	http.NotFound(w, r)
}

func HTTP(h http.Handler) Handler { return func(c *Call) { h.ServeHTTP(c.Writer, c.Request) } }
func Recover() Handler {
	return func(c *Call) {
		defer func() {
			if recover() != nil {
				c.Abort()
				if !c.Writer.Written() {
					http.Error(c.Writer, "internal server error", 500)
				}
			}
		}()
		c.Next()
	}
}

var AccessLog io.Writer = os.Stdout
