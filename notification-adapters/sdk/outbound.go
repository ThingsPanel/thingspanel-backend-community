package sdk

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

// PublicDestinations returns the exact addresses the caller may dial. Do not
// pass the hostname to the dialer again after checking its DNS results.
func PublicDestinations(ctx context.Context, host string) ([]net.IPAddr, error) {
	if host == "" || strings.ContainsAny(host, "%/\\ \t\r\n") {
		return nil, errors.New("invalid destination")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("destination unresolved")
	}
	for _, ip := range ips {
		if !PublicUnicast(ip.IP) || ip.Zone != "" {
			return nil, errors.New("destination is not public")
		}
	}
	return ips, nil
}
