package middleware

import (
	"fmt"
	"project/pkg/endpoint"
	"project/pkg/logredact"
	"time"
)

// Apply the shared credential redaction rules before writing the request URI.
func AccessLogger() endpoint.Handler {
	return func(c *endpoint.Call) {
		start := time.Now()
		c.Next()
		fmt.Fprintf(endpoint.AccessLog, "%s | %d | %s | %s %q\n", start.UTC().Format(time.RFC3339), c.Writer.Status(), time.Since(start), c.Request.Method, logredact.URL(c.Request.URL.RequestURI()))
	}
}
