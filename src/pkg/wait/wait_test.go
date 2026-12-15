// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package wait provides functions for waiting on Kubernetes resources and network endpoints.
package wait

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestWaitForSingleResourceMatchingCriteria(t *testing.T) {
	t.Parallel()

	resource := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	configMap := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "settings", "namespace": "demo"},
	}}
	newClient := func() *dynamicfake.FakeDynamicClient {
		return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{resource: "ConfigMapList"}, configMap.DeepCopy())
	}
	t.Run("existing resource", func(t *testing.T) {
		require.NoError(t, waitForSingleResourceMatchingCriteria(t.Context(), newClient(), resource, "demo", time.Now().Add(time.Second)))
	})
	t.Run("different namespace", func(t *testing.T) {
		err := waitForSingleResourceMatchingCriteria(t.Context(), newClient(), resource, "other", time.Now().Add(25*time.Millisecond))
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
	t.Run("list failure", func(t *testing.T) {
		listErr := errors.New("list unavailable")
		client := newClient()
		client.PrependReactor("list", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, listErr
		})
		err := waitForSingleResourceMatchingCriteria(t.Context(), client, resource, "demo", time.Now().Add(time.Second))
		require.ErrorIs(t, err, listErr)
	})
}

func TestListResourcesWithSelector(t *testing.T) {
	t.Parallel()

	resource := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	kind := schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}
	configMap := func(name, namespace, app string) *unstructured.Unstructured {
		item := &unstructured.Unstructured{}
		item.SetGroupVersionKind(kind)
		item.SetName(name)
		item.SetNamespace(namespace)
		item.SetLabels(map[string]string{"app": app})
		return item
	}
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
		configMap("matched", "demo", "zarf"), configMap("other-label", "demo", "other"), configMap("other-namespace", "other", "zarf"))
	mapping := &meta.RESTMapping{Resource: resource, GroupVersionKind: kind, Scope: meta.RESTScopeNamespace}

	items, err := listResourcesWithSelector(t.Context(), client, mapping, "app=zarf", "demo")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "matched", items[0].Name)
	require.Equal(t, "demo", items[0].Namespace)
	require.Equal(t, kind.GroupKind(), items[0].GroupKind)

	err = client.Resource(resource).Namespace("demo").Delete(t.Context(), "matched", metav1.DeleteOptions{})
	require.NoError(t, err)
	items, err = listResourcesWithSelector(t.Context(), client, mapping, "app=zarf", "demo")
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestNetworkWaitLogsStatusWithoutAddress(t *testing.T) {
	const address = "user:password@example.test:8443/private-path?token=private-query"
	var output bytes.Buffer
	l, err := logger.NewWithOptions(logger.WithLevel(logger.Debug), logger.WithFormat(logger.FormatJSON), logger.WithDestination(&output))
	require.NoError(t, err)
	ctx := logger.WithContext(t.Context(), l)
	probe := func(_ context.Context, _, target, status string, _ time.Duration) (bool, error) {
		require.Equal(t, address, target)
		require.Equal(t, "204", status)
		return true, nil
	}
	require.NoError(t, waitForNetwork(ctx, "https", address, "204", time.Second, time.Millisecond, probe))
	logs := output.String()
	require.Contains(t, logs, `"expectedStatus":204`)
	for _, value := range []string{"password", "example.test", "private-path", "private-query"} {
		require.NotContains(t, logs, value)
	}
}

func TestHTTPWaitFailureIncludesSafeOrigin(t *testing.T) {
	const address = "test-user:test-password@example.test:8443/private-path?token=private-query#private-fragment"
	probeErr := &url.Error{Op: "Get", URL: "https://" + address, Err: errors.New("private redirect target")}
	probe := func(context.Context, string, string, string, time.Duration) (bool, error) {
		return false, retry.Unrecoverable(probeErr)
	}

	err := waitForNetwork(t.Context(), "https", address, "204", time.Second, time.Millisecond, probe)
	require.ErrorIs(t, err, probeErr)
	require.ErrorContains(t, err, "https://example.test:8443")
	for _, value := range []string{"test-user", "test-password", "private-path", "private-query", "private-fragment", "private redirect target"} {
		require.NotContains(t, err.Error(), value)
	}
}

func TestIsJSONPathWaitType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		waitType string
		expected bool
	}{
		{
			name:     "JSONPath with availableReplicas",
			waitType: "{.status.availableReplicas}=1",
			expected: true,
		},
		{
			name:     "JSONPath with container ready status",
			waitType: "{.status.containerStatuses[0].ready}=true",
			expected: true,
		},
		{
			name:     "JSONPath with container port",
			waitType: "{.spec.containers[0].ports[0].containerPort}=80",
			expected: true,
		},
		{
			name:     "JSONPath with nodeName",
			waitType: "{.spec.nodeName}=knode0",
			expected: true,
		},
		{
			name:     "condition type Ready",
			waitType: "Ready",
			expected: false,
		},
		{
			name:     "condition type delete",
			waitType: "delete",
			expected: false,
		},
		{
			name:     "empty string",
			waitType: "",
			expected: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := isJSONPathWaitType(tt.waitType)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestProbeNetworkHTTP(t *testing.T) {
	t.Parallel()
	successServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(successServer.Close)

	hangingServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(hangingServer.Close)

	notFoundServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(notFoundServer.Close)

	successServerURL := strings.TrimPrefix(successServer.URL, "http://")
	notFoundServerURL := strings.TrimPrefix(notFoundServer.URL, "http://")
	hangingServerURL := strings.TrimPrefix(hangingServer.URL, "http://")
	closedTCPAddress := closedLocalTCPAddress(t)

	tests := []struct {
		name         string
		host         string
		condition    string
		waitInterval time.Duration
		wantOK       bool
		expectErr    bool
		errContains  string
	}{
		{
			name:      "success condition accepts 2xx",
			host:      successServerURL,
			condition: "success",
			wantOK:    true,
		},
		{
			name:      "success condition rejects 404",
			host:      notFoundServerURL,
			condition: "success",
			wantOK:    false,
		},
		{
			name:      "status code condition accepts matching code",
			host:      notFoundServerURL,
			condition: "404",
			wantOK:    true,
		},
		{
			name:      "status code condition rejects non-matching code",
			host:      notFoundServerURL,
			condition: "200",
			wantOK:    false,
		},
		{
			name:      "closed port returns error",
			host:      closedTCPAddress,
			condition: "success",
			wantOK:    false,
			expectErr: true,
		},
		{
			name:         "hanging server returns error",
			host:         hangingServerURL,
			condition:    "success",
			waitInterval: 100 * time.Millisecond,
			wantOK:       false,
			expectErr:    true,
		},
		{
			name:        "invalid status code returns before network probe",
			host:        closedTCPAddress,
			condition:   "not-a-code",
			wantOK:      false,
			errContains: "http status code not-a-code is not an integer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			waitInterval := tt.waitInterval
			if waitInterval == 0 {
				waitInterval = 500 * time.Millisecond
			}
			ok, err := probeNetwork(t.Context(), "http", tt.host, tt.condition, waitInterval)
			if tt.expectErr || tt.errContains != "" {
				require.Error(t, err)
				if tt.errContains != "" {
					require.ErrorContains(t, err, tt.errContains)
				}
				require.False(t, ok)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantOK, ok)
		})
	}
}

func TestProbeNetworkTCP(t *testing.T) {
	t.Parallel()

	addr := startFakeTCPServer(t)
	ok, err := probeNetwork(t.Context(), "tcp", addr, "", 100*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = probeNetwork(t.Context(), "tcp", closedLocalTCPAddress(t), "", 100*time.Millisecond)
	require.Error(t, err)
	require.False(t, ok)
}

func TestWaitForNetwork(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		cancelContext  bool
		contextTimeout time.Duration
		probe          func(context.Context, string, string, string, time.Duration) (bool, error)
		timeout        time.Duration
		interval       time.Duration
		wantErr        string
		attempts       int
	}{
		{
			name: "success on first probe",
			probe: func(context.Context, string, string, string, time.Duration) (bool, error) {
				return true, nil
			},
			timeout:  time.Second,
			interval: 10 * time.Millisecond,
			attempts: 1,
		},
		{
			name: "success after retry",
			probe: func() func(context.Context, string, string, string, time.Duration) (bool, error) {
				attempts := 0
				return func(context.Context, string, string, string, time.Duration) (bool, error) {
					attempts++
					return attempts == 2, nil
				}
			}(),
			timeout:  time.Second,
			interval: 10 * time.Millisecond,
			attempts: 2,
		},
		{
			name:          "context cancelled",
			cancelContext: true,
			probe:         neverReadyProbe,
			timeout:       time.Second,
			interval:      time.Second,
			wantErr:       "wait cancelled: context canceled",
		},
		{
			name:           "context deadline exceeded",
			contextTimeout: 100 * time.Millisecond,
			probe:          neverReadyProbe,
			timeout:        time.Second,
			interval:       time.Second,
			wantErr:        "wait cancelled: context deadline exceeded",
		},
		{
			name:     "internal timeout",
			probe:    neverReadyProbe,
			timeout:  100 * time.Millisecond,
			interval: 10 * time.Millisecond,
			wantErr:  "wait timed out: context deadline exceeded",
		},
		{
			name: "retryable probe errors are retried",
			probe: func() func(context.Context, string, string, string, time.Duration) (bool, error) {
				attempts := 0
				return func(context.Context, string, string, string, time.Duration) (bool, error) {
					attempts++
					if attempts < 2 {
						return false, errors.New("not ready")
					}
					return true, nil
				}
			}(),
			timeout:  time.Second,
			interval: 10 * time.Millisecond,
			attempts: 2,
		},
		{
			name: "unrecoverable probe errors return immediately",
			probe: func(context.Context, string, string, string, time.Duration) (bool, error) {
				return false, retry.Unrecoverable(errors.New("invalid condition"))
			},
			timeout:  time.Second,
			interval: 10 * time.Millisecond,
			wantErr:  "invalid condition",
			attempts: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			if tt.contextTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.contextTimeout)
				t.Cleanup(cancel)
			}
			if tt.cancelContext {
				cancelCtx, cancel := context.WithCancel(ctx)
				cancel()
				ctx = cancelCtx
				t.Cleanup(cancel)
			}
			attempts := 0
			probe := func(ctx context.Context, protocol string, address string, condition string, waitInterval time.Duration) (bool, error) {
				attempts++
				return tt.probe(ctx, protocol, address, condition, waitInterval)
			}

			start := time.Now()
			err := waitForNetwork(ctx, "test", "unused", "", tt.timeout, tt.interval, probe)
			elapsed := time.Since(start)

			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}
			if tt.attempts > 0 {
				require.Equal(t, tt.attempts, attempts)
			}
			require.Less(t, elapsed, time.Second, "forNetwork should return promptly")
		})
	}
}

func startFakeTCPServer(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close() //nolint:errcheck
		}
	}()

	return ln.Addr().String()
}

func closedLocalTCPAddress(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

func neverReadyProbe(context.Context, string, string, string, time.Duration) (bool, error) {
	return false, nil
}
