package web

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	loginInternal = "internal"
	loginSAML     = "saml"
	loginLDAP     = "ldap"
)

var loginAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "gocast_login_attempts_total",
	Help: "Login attempts by method (internal, saml, ldap) and result (success, failure)",
}, []string{"method", "result"})

func countLogin(method string, ok bool) {
	result := "failure"
	if ok {
		result = "success"
	}
	loginAttempts.WithLabelValues(method, result).Inc()
}

// logLogin records a sign-in with the address it came from, so a session seen in the
// access log can be traced to an account. last_login alone keeps only the latest one.
func logLogin(req *http.Request, method string, uid uint) {
	logger.Info("login", "method", method, "user", uid, "ip", clientIP(req))
}

// logLoginFailure records a rejected sign-in, without the username: a password typed
// into the username field must not end up in the logs.
func logLoginFailure(req *http.Request, method string) {
	logger.Info("login failed", "method", method, "ip", clientIP(req))
}

// clientIP is the address of the client behind Traefik, which sets X-Real-Ip from the
// connection it accepted.
func clientIP(req *http.Request) string {
	if ip := req.Header.Get("X-Real-Ip"); ip != "" {
		return ip
	}
	return req.RemoteAddr
}
