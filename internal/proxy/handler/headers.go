package handler

import (
	"net/http"
	"strings"

	"golang.org/x/net/http/httpguts"
)

var hopByHopHeaderNames = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"proxy-connection":    {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

func isUpgradeRequest(header http.Header) bool {
	for name, values := range header {
		if strings.EqualFold(name, "Upgrade") {
			for _, value := range values {
				if strings.TrimSpace(value) != "" {
					return true
				}
			}
			continue
		}
	}

	for _, token := range connectionHeaderTokens(header) {
		if strings.EqualFold(token, "upgrade") {
			return true
		}
	}

	return false
}

type blockedHeaders map[string]struct{}

// removeHopByHopHeaders removes both known connection-specific fields and
// fields nominated by Connection. Connection tokens must be collected before
// the Connection header itself is deleted. Keep them for later trailers.
func removeHopByHopHeaders(header http.Header) blockedHeaders {
	blocked := make(blockedHeaders, len(hopByHopHeaderNames))
	for name := range hopByHopHeaderNames {
		blocked[name] = struct{}{}
	}
	for _, token := range connectionHeaderTokens(header) {
		blocked[strings.ToLower(token)] = struct{}{}
	}

	for name := range header {
		if _, remove := blocked[strings.ToLower(name)]; remove {
			delete(header, name)
		}
	}
	return blocked
}

func (blocked blockedHeaders) allowTrailer(name string) bool {
	_, skip := blocked[strings.ToLower(name)]
	return !skip && !strings.EqualFold(name, "X-Request-ID") && httpguts.ValidTrailerHeader(name)
}

// Announce the permitted names before WriteHeader. Only the names are known
// at this point, and more can arrive when the body reaches EOF.
func (blocked blockedHeaders) announceTrailers(dst, trailers http.Header) map[string]bool {
	if len(trailers) == 0 {
		return nil
	}
	announced := make(map[string]bool, len(trailers))
	for name := range trailers {
		if blocked.allowTrailer(name) {
			dst.Add("Trailer", name)
			announced[name] = true
		}
	}
	return announced
}

func (blocked blockedHeaders) copyTrailers(dst, trailers http.Header, announced map[string]bool) {
	for name, values := range trailers {
		if !announced[name] {
			if !blocked.allowTrailer(name) {
				continue
			}
			name = http.TrailerPrefix + name
		}
		dst[name] = values
	}
}

func connectionHeaderTokens(header http.Header) []string {
	var tokens []string
	for name, values := range header {
		if !strings.EqualFold(name, "Connection") {
			continue
		}

		for _, value := range values {
			for _, token := range strings.Split(value, ",") {
				if token = strings.TrimSpace(token); token != "" {
					tokens = append(tokens, token)
				}
			}
		}
	}
	return tokens
}
