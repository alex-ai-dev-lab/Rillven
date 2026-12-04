package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func testTLSFiles(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, os.WriteFile(certFile, certPEM, 0600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600))
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(certPEM))
	return certFile, keyFile, roots
}

func TestLoadServerTLSConfig(t *testing.T) {
	cert, key, _ := testTLSFiles(t)
	_, otherKey, _ := testTLSFiles(t)
	invalid := filepath.Join(t.TempDir(), "invalid.pem")
	require.NoError(t, os.WriteFile(invalid, []byte("invalid PEM"), 0600))
	for _, tt := range []struct {
		name, cert, key string
		wantErr         string
	}{
		{"http", "", "", ""}, {"https", cert, key, ""},
		{"cert only", cert, "", "configured together"},
		{"key only", "", key, "configured together"},
		{"missing cert", cert + ".missing", key, "load TLS_CERT_FILE"},
		{"missing key", cert, key + ".missing", "load TLS_CERT_FILE"},
		{"invalid cert", invalid, key, "load TLS_CERT_FILE"},
		{"invalid key", cert, invalid, "load TLS_CERT_FILE"},
		{"mismatched key", cert, otherKey, "load TLS_CERT_FILE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config, err := loadServerTLSConfig(tt.cert, tt.key)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, config)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.cert == "", config == nil)
			}
		})
	}
}

func TestSessionCookieSecure(t *testing.T) {
	for _, tt := range []struct {
		tlsEnabled        bool
		address, override string
		want              bool
	}{
		{false, "http://localhost:3000", "", false},
		{false, "HTTPS://example.com", "", true},
		{true, "http://localhost:3000", "", true},
		{true, "https://example.com", "false", false},
		{false, "http://localhost:3000", "true", true},
	} {
		require.Equal(t, tt.want, sessionCookieSecure(tt.tlsEnabled, tt.address, tt.override))
	}
}

func TestConfigureTrustedProxies(t *testing.T) {
	for _, tt := range []struct{ proxies, want string }{
		{"", "192.0.2.1"},
		{" 192.0.2.0/24 , 127.0.0.1 ", "198.51.100.1"},
	} {
		engine := gin.New()
		require.NoError(t, configureTrustedProxies(engine, tt.proxies))
		engine.GET("/", func(c *gin.Context) { c.String(200, c.ClientIP()) })
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.1:1234"
		req.Header.Set("X-Forwarded-For", "198.51.100.1")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		require.Equal(t, tt.want, response.Body.String())
	}
	require.Error(t, configureTrustedProxies(gin.New(), "invalid CIDR"))
}

func TestListenAndServeHTTPAndHTTPSGracefulShutdown(t *testing.T) {
	for _, secure := range []bool{false, true} {
		scheme := "http"
		if secure {
			scheme = "https"
		}
		t.Run(scheme, func(t *testing.T) {
			cert, key, roots := testTLSFiles(t)
			config, err := loadServerTLSConfig(cert, key)
			require.NoError(t, err)
			if !secure {
				config = nil
			}
			// Reserve an ephemeral address for the production ListenAndServe path.
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			addr := listener.Addr().String()
			require.NoError(t, listener.Close())
			entered, release := make(chan struct{}), make(chan struct{})
			srv := &http.Server{Addr: addr, TLSConfig: config, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/drain" {
					close(entered)
					<-release
				}
				if (r.TLS != nil) != secure {
					t.Error("incorrect request TLS state")
				}
				_, _ = io.WriteString(w, "ok")
			})}
			t.Cleanup(func() { _ = srv.Close() })
			served := make(chan error, 1)
			go func() { served <- listenAndServe(srv) }()
			transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: true}
			t.Cleanup(transport.CloseIdleConnections)
			client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
			url := scheme + "://" + addr
			require.Eventually(t, func() bool {
				resp, err := client.Get(url)
				if err != nil {
					return false
				}
				defer resp.Body.Close()
				if secure {
					require.Equal(t, 2, resp.ProtoMajor)
				}
				body, err := io.ReadAll(resp.Body)
				return err == nil && string(body) == "ok"
			}, 5*time.Second, 10*time.Millisecond)
			// Removing the mounted files must not change the already loaded identity.
			require.NoError(t, os.Remove(cert))
			require.NoError(t, os.Remove(key))
			transport.CloseIdleConnections()
			requestDone := make(chan error, 1)
			go func() {
				resp, err := client.Get(url + "/drain")
				if err == nil {
					_, err = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
				}
				requestDone <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("request did not start")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			stopped := make(chan error, 1)
			go func() { stopped <- srv.Shutdown(ctx) }()
			select {
			case err := <-stopped:
				t.Fatalf("shutdown returned before request drained: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			close(release)
			require.NoError(t, <-requestDone)
			require.NoError(t, <-stopped)
			require.ErrorIs(t, <-served, http.ErrServerClosed)
		})
	}
}
