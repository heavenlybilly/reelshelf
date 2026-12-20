package webapp

import (
	"net/http"
	"net/url"
	"strings"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: https://image.tmdb.org; connect-src 'self'; font-src 'self'; " +
	"media-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) setSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	headers := w.Header()
	headers.Set("Content-Security-Policy", contentSecurityPolicy)
	headers.Set("X-Content-Type-Options", "nosniff")
	headers.Set("X-Frame-Options", "DENY")
	headers.Set("Referrer-Policy", "no-referrer")
	headers.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
	if s.config.SecureCookies && s.effectiveScheme(r) == "https" {
		headers.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func isPublicEndpoint(method, path string) bool {
	switch method {
	case http.MethodGet:
		return path == "/api/auth/status" || path == "/api/health" ||
			path == "/api/health/live" || path == "/api/health/ready"
	case http.MethodPost:
		return path == "/api/auth/setup" || path == "/api/auth/login"
	default:
		return false
	}
}

/*
 * sameOriginRequest защищает login, setup, logout и остальные изменяющие
 * запросы от cross-origin и login CSRF. Браузеры передают Origin для fetch и
 * form POST; при отсутствии Origin проверяется Referer. Небраузерные клиенты
 * без этих заголовков не блокируются, но всё равно проходят CSRF-проверку
 * после аутентификации.
 */
func (s *Server) sameOriginRequest(r *http.Request) bool {
	for _, value := range r.Header.Values("Sec-Fetch-Site") {
		for _, site := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(site), "cross-site") {
				return false
			}
		}
	}
	expectedScheme := s.effectiveScheme(r)
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return false
		}
		return strings.EqualFold(parsed.Scheme, expectedScheme) && strings.EqualFold(parsed.Host, r.Host)
	}
	referer := strings.TrimSpace(r.Header.Get("Referer"))
	if referer != "" {
		parsed, err := url.Parse(referer)
		if err != nil || parsed.User != nil {
			return false
		}
		return strings.EqualFold(parsed.Scheme, expectedScheme) && strings.EqualFold(parsed.Host, r.Host)
	}
	return true
}
