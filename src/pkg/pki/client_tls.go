// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package pki

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
)

// ClientTLSFiles identifies PEM files for client-side trust roots and identity.
// CAFile is optional. CertFile and KeyFile must be supplied together.
type ClientTLSFiles struct {
	CAFile   string
	CertFile string
	KeyFile  string
}

// TransportWithClientTLS clones base and adds trust roots and a client identity.
// A nil base uses http.DefaultTransport. The updated settings apply to every TLS
// handshake made by the returned transport.
func TransportWithClientTLS(base *http.Transport, files ClientTLSFiles) (*http.Transport, error) {
	if (files.CertFile == "") != (files.KeyFile == "") {
		return nil, fmt.Errorf("client certificate and private key must be provided together")
	}
	if base == nil {
		var ok bool
		base, ok = http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("default HTTP transport is not an http.Transport")
		}
	}
	hasTLSFiles := files != (ClientTLSFiles{})
	if hasTLSFiles && (base.DialTLSContext != nil || base.DialTLS != nil) { //nolint:staticcheck // A legacy TLS dialer also bypasses TLSClientConfig.
		return nil, fmt.Errorf("client TLS files cannot be combined with a custom TLS dialer")
	}
	transport := base.Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	if hasTLSFiles {
		// Session resumption can carry TLS state from a handshake under the base policy.
		transport.TLSClientConfig.ClientSessionCache = nil
	}
	if files.CAFile != "" {
		ca, err := os.ReadFile(files.CAFile)
		if err != nil {
			return nil, fmt.Errorf("unable to read CA bundle: %w", err)
		}
		roots := transport.TLSClientConfig.RootCAs
		if roots == nil {
			roots, err = x509.SystemCertPool()
			if err != nil || roots == nil {
				roots = x509.NewCertPool()
			}
		} else {
			roots = roots.Clone()
		}
		if !roots.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("CA bundle contains no valid certificates")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	if files.CertFile != "" {
		cert, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("unable to load client certificate and private key: %w", err)
		}
		transport.TLSClientConfig.Certificates = []tls.Certificate{cert}
		transport.TLSClientConfig.GetClientCertificate = nil
	}
	return transport, nil
}
