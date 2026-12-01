// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package testutil

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry/handlers"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory" // used for docker test registry
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/pki"
)

// SetupInMemoryRegistryMTLS starts an isolated registry and returns its address and client TLS material.
func SetupInMemoryRegistryMTLS(ctx context.Context, t *testing.T) (string, pki.GeneratedPKI) {
	t.Helper()
	serverPKI, clientPKI, err := pki.GenerateMTLSCerts(t.Name(), []string{"localhost"}, "localhost", "registry-client")
	require.NoError(t, err)
	serverCert, err := tls.X509KeyPair(serverPKI.Cert, serverPKI.Key)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(clientPKI.CA))

	config := &configuration.Configuration{}
	config.Log.AccessLog.Disabled = true
	config.Storage = map[string]configuration.Parameters{"inmemory": {}}
	app := handlers.NewApp(ctx, config)
	server := httptest.NewUnstartedServer(app)
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientCAs:    roots,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	server.StartTLS()
	t.Cleanup(server.Close)

	return server.Listener.Addr().String(), clientPKI
}

// SetupInMemoryRegistryDynamic starts an in-memory registry on an auto-allocated port.
func SetupInMemoryRegistryDynamic(ctx context.Context, t *testing.T) string {
	t.Helper()
	return SetupInMemoryRegistry(ctx, t, 0)
}

// SetupInMemoryRegistry starts an in-memory registry and returns its localhost address.
// A port of zero lets the OS choose the port.
func SetupInMemoryRegistry(ctx context.Context, t *testing.T, port int) string {
	t.Helper()
	config := &configuration.Configuration{}
	config.Catalog.MaxEntries = 1000
	config.Storage = configuration.Storage{
		"inmemory": {},
		"delete":   {"enabled": true},
	}
	app := newRegistryApp(ctx, t, config)
	return serveRegistry(t, port, app, nil)
}

// SetupInMemoryRegistryTLSAuth starts a TLS-enabled, basic-authenticated in-memory registry and returns its address.
func SetupInMemoryRegistryTLSAuth(ctx context.Context, t *testing.T, username, password string) string {
	t.Helper()
	certs, err := pki.GeneratePKI("localhost")
	require.NoError(t, err)
	cert, err := tls.X509KeyPair(certs.Cert, certs.Key)
	require.NoError(t, err)

	app := newRegistryApp(ctx, t, &configuration.Configuration{
		Storage: configuration.Storage{"inmemory": {}},
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestUsername, requestPassword, ok := r.BasicAuth()
		if !ok || requestUsername != username || requestPassword != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		app.ServeHTTP(w, r)
	})
	return serveRegistry(t, 0, handler, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
}

func newRegistryApp(ctx context.Context, t *testing.T, config *configuration.Configuration) *handlers.App {
	t.Helper()
	logrus.SetOutput(io.Discard)
	app := handlers.NewApp(ctx, config)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	return app
}

func serveRegistry(t *testing.T, port int, handler http.Handler, tlsConfig *tls.Config) string {
	t.Helper()
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	require.NoError(t, err, "listen for test registry on port %d", port)
	_, boundPort, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	address := net.JoinHostPort("localhost", boundPort)

	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	server := &http.Server{Handler: handler}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("close test registry at %s: %v", address, err)
		}
		if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve test registry at %s: %v", address, err)
		}
	})
	return address
}
