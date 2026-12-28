package endpoint

import (
	"io"
	"net/http"
	"os"
	"path"
	"strings"
)

// Scope captures a common prefix and middleware during declaration only.
// Each operation is independently callable after registration.
type Scope struct {
	ops      *[]Operation
	prefix   string
	handlers []Handler
}

type Operation struct {
	Method, Path string
	Serve        http.HandlerFunc
}

func NewScope() *Scope                   { return &Scope{ops: new([]Operation)} }
func (g *Scope) Operations() []Operation { return *g.ops }

func (g *Scope) Use(h ...Handler) { g.handlers = append(g.handlers, h...) }
func (g *Scope) Group(p string, h ...Handler) *Scope {
	return &Scope{ops: g.ops, prefix: path.Join("/", g.prefix, p), handlers: append(append([]Handler{}, g.handlers...), h...)}
}
func (g *Scope) Handle(m, p string, h ...Handler) {
	pattern := path.Join("/", g.prefix, p)
	if strings.HasSuffix(p, "/") && pattern != "/" {
		pattern += "/"
	}
	if len(h) == 0 {
		panic("missing handler for " + m + " " + pattern)
	}
	chain := append(append([]Handler{}, g.handlers...), h...)
	serve := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != m {
			http.NotFound(w, r)
			return
		}
		call := NewCall(w, r)
		call.pattern, call.chain = pattern, chain
		call.Next()
	}
	*g.ops = append(*g.ops, Operation{Method: m, Path: pattern, Serve: serve})
}
func (g *Scope) GET(p string, h ...Handler)    { g.Handle("GET", p, h...) }
func (g *Scope) POST(p string, h ...Handler)   { g.Handle("POST", p, h...) }
func (g *Scope) PUT(p string, h ...Handler)    { g.Handle("PUT", p, h...) }
func (g *Scope) DELETE(p string, h ...Handler) { g.Handle("DELETE", p, h...) }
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
