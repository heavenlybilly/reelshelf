package webapp

import (
	"net"
	"net/http"
	"strings"
)

func parseRemoteIP(address string) net.IP {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = strings.Trim(address, "[]")
	}
	return net.ParseIP(host)
}

func parseForwardedIP(value string) net.IP {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "\"")
	if ip := net.ParseIP(strings.Trim(value, "[]")); ip != nil {
		return ip
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		return net.ParseIP(host)
	}
	return nil
}

func (s *Server) isTrustedProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, network := range s.trustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

/*
 * clientIP возвращает адрес непосредственного клиента. Forwarding-заголовки
 * учитываются только если непосредственный отправитель входит в явно
 * настроенный список доверенных прокси. Цепочка X-Forwarded-For разбирается
 * справа налево: доверенные прокси пропускаются, первый недоверенный адрес
 * считается клиентом, поэтому подделанные левые значения игнорируются.
 */
func (s *Server) clientIP(r *http.Request) string {
	remote := parseRemoteIP(r.RemoteAddr)
	if remote == nil {
		return r.RemoteAddr
	}
	if !s.isTrustedProxy(remote) {
		return remote.String()
	}
	if forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ","); strings.TrimSpace(forwarded) != "" {
		parts := strings.Split(forwarded, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := parseForwardedIP(parts[i])
			if candidate == nil {
				return remote.String()
			}
			if s.isTrustedProxy(candidate) {
				continue
			}
			return candidate.String()
		}
		if len(parts) > 0 {
			if candidate := parseForwardedIP(parts[0]); candidate != nil {
				return candidate.String()
			}
		}
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if candidate := parseForwardedIP(realIP); candidate != nil {
			return candidate.String()
		}
	}
	return remote.String()
}

func clientIPFromRequest(r *http.Request) string {
	if ip, ok := r.Context().Value(clientIPKey).(string); ok && ip != "" {
		return ip
	}
	remote := parseRemoteIP(r.RemoteAddr)
	if remote == nil {
		return r.RemoteAddr
	}
	return remote.String()
}

func (s *Server) effectiveScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	remote := parseRemoteIP(r.RemoteAddr)
	if !s.isTrustedProxy(remote) {
		return "http"
	}
	values := r.Header.Values("X-Forwarded-Proto")
	for i := len(values) - 1; i >= 0; i-- {
		parts := strings.Split(values[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			scheme := strings.ToLower(strings.TrimSpace(parts[j]))
			if scheme == "http" || scheme == "https" {
				return scheme
			}
		}
	}
	return "http"
}
