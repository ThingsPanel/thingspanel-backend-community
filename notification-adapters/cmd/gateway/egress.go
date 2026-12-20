package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsUnspecified() && !net.ParseIP("100.64.0.0").Equal(ip) && !(ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1] >= 64 && ip.To4()[1] <= 127)
}
func egress(path string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" {
			http.Error(w, "CONNECT required", 405)
			return
		}
		host, port, e := net.SplitHostPort(r.Host)
		if e != nil || port != "443" || net.ParseIP(host) != nil {
			http.Error(w, "destination denied", 403)
			return
		}
		raw, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Header.Get("Proxy-Authorization"), "Basic "))
		if e != nil {
			http.Error(w, "proxy auth required", 407)
			return
		}
		_, token, ok := strings.Cut(string(raw), ":")
		if !ok {
			http.Error(w, "proxy auth required", 407)
			return
		}
		routes, e := readRoutes(path)
		if e != nil {
			http.Error(w, "unavailable", 503)
			return
		}
		allowed := false
		for _, v := range routes {
			if subtle.ConstantTimeCompare([]byte(proxyToken(v.Token)), []byte(token)) == 1 {
				for _, h := range v.EgressHosts {
					if host == h {
						allowed = true
					}
				}
			}
		}
		if !allowed {
			http.Error(w, "destination denied", 403)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
		if e != nil || len(ips) == 0 {
			http.Error(w, "DNS failed", 502)
			return
		}
		for _, ip := range ips {
			if !publicIP(ip.IP) {
				http.Error(w, "destination denied", 403)
				return
			}
		}
		up, e := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ips[0].IP.String(), port))
		if e != nil {
			http.Error(w, "connect failed", 502)
			return
		}
		h, ok := w.(http.Hijacker)
		if !ok {
			up.Close()
			http.Error(w, "unsupported", 500)
			return
		}
		down, b, e := h.Hijack()
		if e != nil {
			up.Close()
			return
		}
		down.SetDeadline(time.Now().Add(90 * time.Second))
		up.SetDeadline(time.Now().Add(90 * time.Second))
		b.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		b.Flush()
		go func() { defer up.Close(); defer down.Close(); io.Copy(up, bufio.NewReader(b)) }()
		go func() { defer up.Close(); defer down.Close(); io.Copy(down, up) }()
	})
}

func proxyToken(token string) string {
	v := sha256.Sum256([]byte("notification-egress-v1:" + token))
	return hex.EncodeToString(v[:])
}
