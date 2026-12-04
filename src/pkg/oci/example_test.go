// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package oci

import (
	"errors"
	"io"
	"net/http"
	"time"

	"oras.land/oras-go/v2/registry/remote/retry"
)

func ExampleWithRetryPolicy() {
	policy := &retry.GenericPolicy{
		MaxRetry: 8,
		MinWait:  250 * time.Millisecond,
		MaxWait:  3 * time.Second,
		Backoff:  retry.DefaultBackoff,
		Retryable: func(response *http.Response, err error) (bool, error) {
			// Retry truncated responses, which ORAS's default predicate does not retry.
			if errors.Is(err, io.ErrUnexpectedEOF) {
				return true, nil
			}
			return retry.DefaultPredicate(response, err)
		},
	}
	_, err := NewOrasRemote("registry.example.com/packages/demo", PlatformForArch("amd64"),
		WithRetryPolicy(policy))
	if err != nil {
		panic(err)
	}
}
