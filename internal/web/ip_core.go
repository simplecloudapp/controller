package web

import (
	"net"
	"strings"
)

func resolveClientIP(cloudflareIP, remoteAddr string) (string, error) {
	address := strings.TrimSpace(cloudflareIP)
	if address == "" {
		host, _, err := net.SplitHostPort(remoteAddr)
		if err != nil {
			return "", invalidOperationError("Unable to determine client IP address")
		}
		address = host
	}

	ip := net.ParseIP(address)
	if ip == nil {
		return "", invalidOperationError("Invalid client IP address")
	}

	return ip.String(), nil
}
