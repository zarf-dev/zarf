// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package wait provides functions for waiting on Kubernetes resources and network endpoints.
package wait

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/zarf-dev/zarf/src/internal/healthchecks"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	cmdwait "k8s.io/kubectl/pkg/cmd/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/cli-utils/pkg/object"
)

// ForResource waits for a Kubernetes resource to meet the specified condition.
// It uses the same logic as `kubectl wait`, with retry logic for resources that don't exist yet.
// If identifier is empty, it will wait for any resource of the given kind to exist.
// This function retries on cluster connection errors, allowing it to wait for a cluster to become available.
func ForResource(ctx context.Context, kind, identifier, condition, namespace string, timeout time.Duration) error {
	l := logger.From(ctx)
	if kind == "" {
		return errors.New("kind is required")
	}

	waitInterval := time.Second
	deadline := time.Now().Add(timeout)

	condition = strings.ReplaceAll(condition, "'", "")

	// Wait for the cluster to become available by polling for a successful REST config.
	var restConfig *rest.Config
	var clientCfg clientcmd.ClientConfig
	var discoveryClient *discovery.DiscoveryClient
	err := wait.PollUntilContextTimeout(ctx, waitInterval, timeout, true, func(_ context.Context) (bool, error) {
		var err error
		loader := clientcmd.NewDefaultClientConfigLoadingRules()
		clientCfg = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loader, nil)
		_, restConfig, err = cluster.ClientAndConfig()
		if err != nil {
			l.Debug("failed to get REST config, retrying", logger.Err(err))
			return false, nil
		}
		discoveryClient, err = discovery.NewDiscoveryClientForConfig(restConfig)
		if err != nil {
			l.Debug("failed to get discovery client, retrying", logger.Err(err))
			return false, nil
		}
		_, err = discoveryClient.ServerVersion()
		if err != nil {
			l.Debug("cluster not reachable, retrying", logger.Err(err))
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("timed out waiting for REST config: %w", err)
	}

	if condition == "" {
		condition = "exists"
	}

	return waitFor(ctx, restConfig, clientCfg, kind, namespace, identifier, condition, deadline)
}

// ForResourceDefaultReady waits for any resource
// If identifier is empty, it will wait for the given kind
// If condition is empty, it will wait for the given identifier to be fully reconciled using healthchecks.
// This functions requires that a cluster is available before it is called
func ForResourceDefaultReady(ctx context.Context, kind, identifier, condition, namespace string, timeout time.Duration) error {
	if kind == "" {
		return errors.New("kind is required")
	}

	deadline := time.Now().Add(timeout)

	condition = strings.ReplaceAll(condition, "'", "")

	loader := clientcmd.NewDefaultClientConfigLoadingRules()
	clientCfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loader, nil)
	_, restConfig, err := cluster.ClientAndConfig()
	if err != nil {
		return err
	}

	return waitFor(ctx, restConfig, clientCfg, kind, namespace, identifier, condition, deadline)
}

func waitFor(ctx context.Context, restConfig *rest.Config, clientCfg clientcmd.ClientConfig, kind string, namespace string, identifier string, condition string, deadline time.Time) error {
	l := logger.From(ctx)
	waitInterval := time.Second
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create discovery client: %w", err)
	}

	// Wait for the resource kind to be resolvable (e.g. CRDs may not be registered yet).
	var mapping *meta.RESTMapping
	err = wait.PollUntilContextTimeout(ctx, waitInterval, time.Until(deadline), true, func(_ context.Context) (bool, error) {
		groupResources, err := restmapper.GetAPIGroupResources(discoveryClient)
		if err != nil {
			return true, fmt.Errorf("failed to get API group resources: %w", err)
		}
		restMapper := restmapper.NewShortcutExpander(restmapper.NewDiscoveryRESTMapper(groupResources), discoveryClient, nil)
		mapping, err = resolveResourceKind(restMapper, kind)
		if err != nil {
			l.Debug("failed to resolve resource kind, retrying")
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("timed out waiting to resolve resource kind %q: %w", kind, err)
	}
	// Log the resource name from discovery because the requested kind can contain template values.
	ctx = logger.With(ctx, logger.String("resource", mapping.Resource.Resource))

	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create dynamic client: %w", err)
	}

	if namespace == "" && mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		ns, _, err := clientCfg.Namespace()
		if err != nil {
			return fmt.Errorf("failed to get users' default namespace: %w", err)
		}
		namespace = ns
		ctx = logger.With(ctx, logger.String("namespace", ns))
	}

	if identifier == "" {
		ctx = logger.With(ctx, logger.String("conditionType", "exists"))
		return waitForSingleResourceMatchingCriteria(ctx, dynamicClient, mapping.Resource, namespace, deadline)
	}

	if condition == "" {
		ctx = logger.With(ctx, logger.String("conditionType", "readiness"))
		return waitForReconciled(ctx, restConfig, dynamicClient, mapping, identifier, namespace, deadline)
	}

	return waitForResourceCondition(ctx, dynamicClient, condition, mapping.GroupVersionKind.GroupKind().String(), identifier, namespace, deadline)
}

// waitForSingleResourceMatchingCriteria waits for at least one resource of the given kind to exist.
func waitForSingleResourceMatchingCriteria(ctx context.Context, dynamicClient dynamic.Interface, resource schema.GroupVersionResource, namespace string, deadline time.Time) error {
	l := logger.From(ctx)
	waitInterval := time.Second
	l.Debug("waiting for any matching resource to exist")

	var resourceClient dynamic.ResourceInterface
	resourceClient = dynamicClient.Resource(resource)
	if namespace != "" {
		resourceClient = dynamicClient.Resource(resource).Namespace(namespace)
	}
	err := wait.PollUntilContextTimeout(ctx, waitInterval, time.Until(deadline), true, func(ctx context.Context) (bool, error) {
		list, err := resourceClient.List(ctx, metav1.ListOptions{Limit: 1})
		if err != nil {
			return true, fmt.Errorf("failed to list resources: %w", err)
		}
		if len(list.Items) > 0 {
			return true, nil
		}
		l.Debug("retrying resource existence check")
		return false, nil
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("timed out waiting for resource of kind %s: %w", resource, err)
		}
		return err
	}
	l.Debug("found resource")
	return nil
}

// resolveResourceKind resolves user input (like "pods", "po", "deployments.v1.apps") to a
// canonical resource mapping. This follows the same approach as kubectl wait's mappingFor function
// and the code here was taken directly from https://github.com/kubernetes/kubernetes/blob/eba75de1565852be1b1f27c811d1b44527b266e5/staging/src/k8s.io/cli-runtime/pkg/resource/builder.go#L772
func resolveResourceKind(restMapper meta.RESTMapper, resourceOrKindArg string) (*meta.RESTMapping, error) {
	fullySpecifiedGVR, groupResource := schema.ParseResourceArg(resourceOrKindArg)
	gvk := schema.GroupVersionKind{}

	if fullySpecifiedGVR != nil {
		gvk, _ = restMapper.KindFor(*fullySpecifiedGVR) //nolint:errcheck // mirrors k8s.io/cli-runtime/pkg/resource/builder.go mappingFor
	}
	if gvk.Empty() {
		gvk, _ = restMapper.KindFor(groupResource.WithVersion("")) //nolint:errcheck // mirrors k8s.io/cli-runtime/pkg/resource/builder.go mappingFor
	}

	if !gvk.Empty() {
		return restMapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	}

	fullySpecifiedGVK, groupKind := schema.ParseKindArg(resourceOrKindArg)
	if fullySpecifiedGVK == nil {
		gvk := groupKind.WithVersion("")
		fullySpecifiedGVK = &gvk
	}

	if !fullySpecifiedGVK.Empty() {
		if mapping, err := restMapper.RESTMapping(fullySpecifiedGVK.GroupKind(), fullySpecifiedGVK.Version); err == nil {
			return mapping, nil
		}
	}

	mapping, err := restMapper.RESTMapping(groupKind, gvk.Version)
	if err != nil {
		if meta.IsNoMatchError(err) {
			return nil, fmt.Errorf("the server doesn't have a resource type %q", groupResource.Resource)
		}
		return nil, err
	}

	return mapping, nil
}

func waitForReconciled(ctx context.Context, restConfig *rest.Config, dynamicClient dynamic.Interface, mapping *meta.RESTMapping,
	identifier, namespace string, deadline time.Time) error {
	l := logger.From(ctx)

	watcher, err := cluster.WatcherForConfig(restConfig)
	if err != nil {
		return fmt.Errorf("failed to create status watcher: %w", err)
	}

	var objs []object.ObjMetadata

	waitInterval := time.Second

	if strings.ContainsRune(identifier, '=') {
		err := wait.PollUntilContextTimeout(ctx, waitInterval, time.Until(deadline), true, func(ctx context.Context) (bool, error) {
			objs, err = listResourcesWithSelector(ctx, dynamicClient, mapping, identifier, namespace)
			if err != nil {
				return true, err
			}
			if len(objs) > 0 {
				return true, nil
			}
			l.Debug("did not find resources matching selector")
			return false, nil
		})
		if err != nil {
			return err
		}
		l.Debug("waiting for resources to be reconciled")
	} else {
		objs = []object.ObjMetadata{
			{
				GroupKind: mapping.GroupVersionKind.GroupKind(),
				Namespace: namespace,
				Name:      identifier,
			},
		}
		l.Debug("waiting for resource to be reconciled")
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, time.Until(deadline))
	defer cancel()

	err = healthchecks.WaitForReady(timeoutCtx, watcher, objs)
	if err != nil {
		return err
	}

	l.Debug("resource(s) are fully reconciled")
	return nil
}

func listResourcesWithSelector(ctx context.Context, dynamicClient dynamic.Interface,
	mapping *meta.RESTMapping, selector, namespace string) ([]object.ObjMetadata, error) {
	var resourceClient dynamic.ResourceInterface
	resourceClient = dynamicClient.Resource(mapping.Resource)
	if namespace != "" {
		resourceClient = dynamicClient.Resource(mapping.Resource).Namespace(namespace)
	}

	list, err := resourceClient.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("failed to list resources: %w", err)
	}

	objs := make([]object.ObjMetadata, 0, len(list.Items))
	for _, item := range list.Items {
		objs = append(objs, object.ObjMetadata{
			GroupKind: mapping.GroupVersionKind.GroupKind(),
			Namespace: item.GetNamespace(),
			Name:      item.GetName(),
		})
	}
	return objs, nil
}

func isJSONPathWaitType(condition string) bool {
	return len(condition) != 0 && condition[0] == '{' && strings.Contains(condition, "=") && strings.Contains(condition, "}")
}

func isExistsCondition(condition string) bool {
	reservedConditions := []string{"create", "exist", "exists"}
	for _, rc := range reservedConditions {
		if strings.EqualFold(condition, rc) {
			return true
		}
	}
	return false
}

func waitForResourceCondition(ctx context.Context, dynamicClient dynamic.Interface, condition, groupKind, identifier, namespace string, deadline time.Time) error {
	var args []string
	var labelSelector string
	if strings.ContainsRune(identifier, '=') {
		args = []string{groupKind}
		labelSelector = identifier
	} else {
		args = []string{fmt.Sprintf("%s/%s", groupKind, identifier)}
	}

	var conditionType, forCondition string
	switch {
	case condition == "delete":
		conditionType = "delete"
		forCondition = "delete"
	case condition == "" || isExistsCondition(condition):
		conditionType = "exists"
		forCondition = "create"
	case isJSONPathWaitType(condition):
		conditionType = "jsonpath"
		forCondition = fmt.Sprintf("jsonpath=%s", condition)
	default:
		conditionType = "condition"
		forCondition = fmt.Sprintf("condition=%s", condition)
	}

	l := logger.From(ctx).With(logger.String("conditionType", conditionType))
	l.Debug("waiting for resource")

	configFlags := genericclioptions.NewConfigFlags(true)
	if namespace != "" {
		configFlags.Namespace = ptr.To(namespace)
	}
	streams := genericiooptions.IOStreams{
		In:     strings.NewReader(""),
		Out:    io.Discard,
		ErrOut: io.Discard,
	}
	flags := cmdwait.NewWaitFlags(configFlags, streams)
	flags.ForCondition = []string{forCondition}
	if labelSelector != "" {
		flags.ResourceBuilderFlags.LabelSelector = &labelSelector
	}

	opts, err := flags.ToOptions(args)
	if err != nil {
		return fmt.Errorf("failed to create wait options: %w", err)
	}
	opts.DynamicClient = dynamicClient

	waitInterval := time.Second
	// Give a smaller timeout per attempt so the poll loop can retry when a resource does not yet exist
	flags.Timeout = time.Second * 10
	// We wrap opts.RunWaitContext here because it errors immediately when waiting for a condition of a resource that does not yet exist
	err = wait.PollUntilContextTimeout(ctx, waitInterval, time.Until(deadline), true, func(_ context.Context) (bool, error) {
		err = opts.RunWaitContext(ctx)
		if err == nil {
			return true, nil
		}
		l.Debug("retrying resource wait")
		return false, nil
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("timed out waiting for %s/%s to be %s: %w", groupKind, identifier, forCondition, err)
		}
		return err
	}
	l.Debug("wait-for condition met")
	return nil
}

// ForNetwork waits for a network endpoint to respond.
func ForNetwork(ctx context.Context, protocol, address, condition string, timeout time.Duration) error {
	waitInterval := time.Second
	return forNetwork(ctx, protocol, address, condition, timeout, waitInterval)
}

var errNetworkNotReady = errors.New("network endpoint not ready")

func forNetwork(ctx context.Context, protocol string, address string, condition string, timeout time.Duration, waitInterval time.Duration) error {
	return waitForNetwork(ctx, protocol, address, condition, timeout, waitInterval, probeNetwork)
}

func waitForNetwork(
	ctx context.Context,
	protocol string,
	address string,
	condition string,
	timeout time.Duration,
	waitInterval time.Duration,
	probe func(context.Context, string, string, string, time.Duration) (bool, error),
) error {
	l := logger.From(ctx)
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	condition = strings.ToLower(condition)
	if condition == "" {
		condition = "success"
	}
	if protocol == "http" || protocol == "https" {
		if condition == "success" {
			l = l.With(logger.String("expectedStatus", "2xx"))
		} else if code, err := strconv.Atoi(condition); err == nil && http.StatusText(code) != "" {
			l = l.With(logger.Int("expectedStatus", code))
		}
	}
	l.Debug("waiting for network endpoint")

	err := retry.Do(func() error {
		ok, err := probe(timeoutCtx, protocol, address, condition, waitInterval)
		if err != nil {
			return err
		}
		if !ok {
			return errNetworkNotReady
		}
		return nil
	},
		retry.Attempts(0),
		retry.Delay(waitInterval),
		retry.DelayType(retry.FixedDelay),
		retry.LastErrorOnly(true),
		retry.Context(timeoutCtx),
		retry.OnRetry(func(_ uint, err error) {
			if !errors.Is(err, errNetworkNotReady) {
				l.Debug("retrying network wait")
			}
		}),
	)
	if err == nil {
		l.Debug("network endpoint condition met")
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if ctx.Err() != nil {
			err = fmt.Errorf("wait cancelled: %w", ctx.Err())
		} else {
			err = fmt.Errorf("wait timed out: %w", context.DeadlineExceeded)
		}
	}
	return logger.CleanURLError(err, protocol+"://"+address)
}

func probeNetwork(ctx context.Context, protocol string, address string, condition string, waitInterval time.Duration) (bool, error) {
	switch protocol {
	case "http", "https":
		return probeHTTP(ctx, protocol, address, condition, waitInterval)
	default:
		return probeTCP(ctx, protocol, address)
	}
}

func probeHTTP(ctx context.Context, protocol string, address string, condition string, waitInterval time.Duration) (ok bool, err error) {
	expectedStatusCode := 0
	if condition != "success" {
		var err error
		expectedStatusCode, err = strconv.Atoi(condition)
		if err != nil {
			return false, retry.Unrecoverable(fmt.Errorf("http status code %s is not an integer: %w", condition, err))
		}
		if http.StatusText(expectedStatusCode) == "" {
			return false, retry.Unrecoverable(errors.New("http status code is unknown"))
		}
	}

	// Create an HTTP client with a per-request timeout that is slightly shorter than our wait-interval to prevent
	// hanging on slow or unresponsive servers.
	requestTimeout := waitInterval - (time.Millisecond * 5)
	if requestTimeout < time.Millisecond {
		requestTimeout = time.Millisecond
	}
	httpClient := &http.Client{
		Timeout: requestTimeout,
	}

	url := fmt.Sprintf("%s://%s", protocol, address)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		err = errors.Join(err, resp.Body.Close())
	}()

	// Default to checking for a 2xx response.
	if condition == "success" {
		return resp.StatusCode >= 200 && resp.StatusCode <= 299, nil
	}

	return resp.StatusCode == expectedStatusCode, nil
}

func probeTCP(ctx context.Context, protocol string, address string) (bool, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, protocol, address)
	if err != nil {
		return false, err
	}
	err = conn.Close()
	if err != nil {
		return false, err
	}
	return true, nil
}
