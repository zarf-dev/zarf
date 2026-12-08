// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package ociv2_test

import (
	"context"
	"time"

	"github.com/oras-project/oras-go/v3/registry/remote/retry"
	ociref "github.com/zarf-dev/zarf/src/pkg/oci/ref"
	ociv2 "github.com/zarf-dev/zarf/src/pkg/oci/v2"
)

func ExampleWithRetryPolicy() {
	policy := &retry.GenericPolicy{
		MaxRetry:  8,
		MinWait:   250 * time.Millisecond,
		MaxWait:   3 * time.Second,
		Backoff:   retry.DefaultBackoff,
		Retryable: retry.DefaultPredicate,
	}
	_, err := ociv2.NewOrasRemote(context.Background(), ociref.Reference{Registry: "registry.example.com", Repository: "packages/demo"}, ociv2.PlatformForArch("amd64"),
		ociv2.WithRetryPolicy(policy))
	if err != nil {
		panic(err)
	}
}
