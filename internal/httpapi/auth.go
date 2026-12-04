package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

func IsControlPath(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/actions/") {
		return true
	}
	if r.Method == http.MethodPost {
		if strings.HasPrefix(r.URL.Path, "/segments/") {
			return true
		}
		if strings.HasPrefix(r.URL.Path, "/genomes/") && strings.HasSuffix(r.URL.Path, "/manifest") {
			return true
		}
	}
	return false
}

func ControlAuth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsControlPath(r) {
			got := []byte(r.Header.Get("Authorization"))
			if subtle.ConstantTimeCompare(got, want) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
