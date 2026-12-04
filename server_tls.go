package main

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// loadServerTLSConfig loads the certificate once per process, before listening.
func loadServerTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	if certFile == "" && keyFile == "" {
		return nil, nil
	}
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("TLS_CERT_FILE and TLS_KEY_FILE must be configured together")
	}
	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS_CERT_FILE / TLS_KEY_FILE: %w", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{certificate}}, nil
}

func listenAndServe(srv *http.Server) error {
	if srv.TLSConfig != nil {
		return srv.ListenAndServeTLS("", "")
	}
	return srv.ListenAndServe()
}

func sessionCookieSecure(tlsEnabled bool, serverAddress, override string) bool {
	if override != "" {
		return override == "true"
	}
	return tlsEnabled || strings.HasPrefix(strings.ToLower(serverAddress), "https")
}

func configureTrustedProxies(engine *gin.Engine, value string) error {
	var proxies []string
	if strings.TrimSpace(value) != "" {
		for _, proxy := range strings.Split(value, ",") {
			proxies = append(proxies, strings.TrimSpace(proxy))
		}
	}
	return engine.SetTrustedProxies(proxies)
}
