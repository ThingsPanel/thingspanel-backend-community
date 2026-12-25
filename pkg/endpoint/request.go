// Package endpoint defines the request-scoped state shared by the community
// controllers. Encore selects the operation and supplies the path parameters.
package endpoint

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Handler func(*Call)
type Call struct {
	Request *http.Request
	Writer  ResponseWriter
	pattern string
	chain   []Handler
	next    int
	aborted bool
	mu      sync.RWMutex
	values  map[string]any
	Errors  []error
}

func NewCall(w http.ResponseWriter, r *http.Request) *Call {
	return &Call{Request: r, Writer: &response{ResponseWriter: w}}
}
func (c *Call) Next() {
	for !c.aborted && c.next < len(c.chain) {
		h := c.chain[c.next]
		c.next++
		h(c)
	}
}
func (c *Call) Abort()                           { c.aborted = true }
func (c *Call) IsAborted() bool                  { return c.aborted }
func (c *Call) AbortWithStatus(s int)            { c.Abort(); c.Writer.WriteHeader(s) }
func (c *Call) AbortWithStatusJSON(s int, v any) { c.Abort(); c.JSON(s, v) }
func (c *Call) Error(err error) {
	if err != nil {
		c.Errors = append(c.Errors, err)
	}
}
func (c *Call) FullPath() string         { return c.pattern }
func (c *Call) Param(name string) string { return c.Request.PathValue(name) }
func (c *Call) Query(name string) string { return c.Request.URL.Query().Get(name) }
func (c *Call) DefaultQuery(name, def string) string {
	q := c.Request.URL.Query()
	if !q.Has(name) {
		return def
	}
	return q.Get(name)
}
func (c *Call) GetHeader(name string) string { return c.Request.Header.Get(name) }
func (c *Call) Header(k, v string) {
	if v == "" {
		c.Writer.Header().Del(k)
	} else {
		c.Writer.Header().Set(k, v)
	}
}
func (c *Call) Status(status int) { c.Writer.WriteHeader(status) }
func (c *Call) JSON(status int, v any) {
	if status == 0 {
		status = http.StatusOK
	}
	b, e := json.Marshal(v)
	if e != nil {
		http.Error(c.Writer, "cannot encode response", 500)
		return
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.Writer.WriteHeader(status)
	if status >= 200 && status != 204 && status != 304 {
		_, _ = c.Writer.Write(b)
	}
}
func (c *Call) SSEvent(event string, data any) {
	fmt.Fprintf(c.Writer, "event: %s\ndata: %v\n\n", event, data)
}
func (c *Call) ClientIP() string {
	ip, _, e := net.SplitHostPort(c.Request.RemoteAddr)
	if e != nil {
		return c.Request.RemoteAddr
	}
	return ip
}
func (c *Call) Set(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.values == nil {
		c.values = make(map[string]any)
	}
	c.values[key] = v
}
func (c *Call) Get(key string) (any, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.values[key]
	return v, ok
}
func (c *Call) GetString(k string) string { v, _ := c.Get(k); s, _ := v.(string); return s }
func (c *Call) MustGet(key string) any {
	v, ok := c.Get(key)
	if !ok {
		panic("missing request value: " + key)
	}
	return v
}
func (c *Call) ctx() context.Context {
	if c.Request == nil {
		return context.Background()
	}
	return c.Request.Context()
}
func (c *Call) Value(k any) any {
	if key, ok := k.(string); ok {
		if v, ok := c.Get(key); ok {
			return v
		}
	}
	return c.ctx().Value(k)
}
func (c *Call) Deadline() (time.Time, bool) { return c.ctx().Deadline() }
func (c *Call) Done() <-chan struct{}       { return c.ctx().Done() }
func (c *Call) Err() error                  { return c.ctx().Err() }
func (c *Call) File(path string)            { http.ServeFile(c.Writer, c.Request, path) }
func (c *Call) PostForm(key string) string  { return c.Request.PostFormValue(key) }
func (c *Call) FormFile(key string) (*multipart.FileHeader, error) {
	f, h, e := c.Request.FormFile(key)
	if e != nil {
		return nil, e
	}
	_ = f.Close()
	return h, nil
}
func (c *Call) SaveUploadedFile(h *multipart.FileHeader, name string) error {
	src, e := h.Open()
	if e != nil {
		return e
	}
	defer src.Close()
	if e = os.MkdirAll(filepath.Dir(name), 0750); e != nil {
		return e
	}
	dst, e := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0640)
	if e != nil {
		return e
	}
	_, e = io.Copy(dst, src)
	closeErr := dst.Close()
	if e != nil {
		return e
	}
	return closeErr
}
func (c *Call) DataFromReader(status int, size int64, kind string, r io.Reader, headers map[string]string) {
	for k, v := range headers {
		c.Header(k, v)
	}
	if size >= 0 {
		c.Header("Content-Length", fmt.Sprint(size))
	}
	c.Header("Content-Type", kind)
	c.Status(status)
	_, _ = io.Copy(c.Writer, r)
}

// ResponseWriter retains streaming, upgrade and deadline control through
// operation logging and the idempotency recorder.
type ResponseWriter interface {
	http.ResponseWriter
	http.Flusher
	http.Hijacker
	io.StringWriter
	Written() bool
	Status() int
	Size() int
	Unwrap() http.ResponseWriter
}
type response struct {
	http.ResponseWriter
	status, size int
}

func (w *response) Written() bool { return w.status != 0 }
func (w *response) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *response) Size() int                   { return w.size }
func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) WriteHeader(code int) {
	if !w.Written() {
		w.status = code
		w.ResponseWriter.WriteHeader(code)
	}
}
func (w *response) Write(b []byte) (int, error) {
	if !w.Written() {
		w.WriteHeader(200)
	}
	n, e := w.ResponseWriter.Write(b)
	w.size += n
	return n, e
}
func (w *response) WriteString(v string) (int, error) { return w.Write([]byte(v)) }
func (w *response) Flush() {
	if !w.Written() {
		w.WriteHeader(200)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}
func (w *response) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}
