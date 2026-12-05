// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package cmd contains the CLI commands for Zarf.
package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/config"
	"github.com/zarf-dev/zarf/src/pkg/cluster"
	"github.com/zarf-dev/zarf/src/pkg/state"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestGetCreds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		outputFormat outputFormat
		file         string
	}{
		{
			name:         "json get creds",
			outputFormat: outputJSON,
			file:         "expected.json",
		},
		{
			name:         "yaml get creds",
			outputFormat: outputYAML,
			file:         "expected.yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			c := &cluster.Cluster{
				Clientset: fake.NewClientset(),
			}

			s := &state.State{
				GitServer: state.GitServerInfo{
					Address:      "https://git-server.com",
					PushUsername: "push-user",
					PushPassword: "push-password",
					PullPassword: "pull-password",
					PullUsername: "pull-user",
				},
				RegistryInfo: state.RegistryInfo{
					PullUsername: "pull-user",
					PushUsername: "push-user",
					PullPassword: "pull-password",
					PushPassword: "push-password",
					Address:      "127.0.0.1:30001",
					Port:         30001,
				},
			}

			b, err := json.Marshal(s)
			require.NoError(t, err)
			secret := corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      state.ZarfStateSecretName,
					Namespace: state.ZarfNamespaceName,
				},
				Data: map[string][]byte{
					state.ZarfStateDataKey: b,
				},
			}
			_, err = c.Clientset.CoreV1().Secrets("zarf").Create(ctx, &secret, metav1.CreateOptions{})
			require.NoError(t, err)
			buf := new(bytes.Buffer)
			getCredsOpts := getCredsOptions{
				outputFormat: tt.outputFormat,
				outputWriter: buf,
				cluster:      c,
			}
			err = getCredsOpts.run(ctx, nil)
			require.NoError(t, err)
			b, err = os.ReadFile(filepath.Join("testdata", "get-creds", tt.file))
			require.NoError(t, err)
			if tt.outputFormat == outputJSON {
				require.JSONEq(t, string(b), buf.String())
			}
			if tt.outputFormat == outputYAML {
				require.YAMLEq(t, string(b), buf.String())
			}
		})
	}
}


func TestGenKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		options    genKeyOptions
		keysExist  bool
		shouldFail bool
	}{
		{
			name:    "gen key",
			options: genKeyOptions{},
		},
		{
			name: "gen key password",
			options: genKeyOptions{
				password: "test-password",
			},
		},
		{
			name: "gen key password-stdin",
			options: genKeyOptions{
				passwordStdin: true,
				reader:        bytes.NewBufferString("test-password"),
			},
		},
		{
			name: "gen key password-stdin empty-string",
			options: genKeyOptions{
				passwordStdin: true,
				reader:        bytes.NewBufferString(""),
			},
			shouldFail: true,
		},
		{
			name: "gen key password-stdin badBytes",
			options: genKeyOptions{
				passwordStdin: true,
				reader:        bytes.NewBuffer([]byte{9, 10}),
			},
			shouldFail: true,
		},
		{
			name: "gen key password bad chars",
			options: genKeyOptions{
				password: "\n\t",
			},
			shouldFail: true,
		},
		{
			name: "gen key password-stdin ensure work with newline",
			options: genKeyOptions{
				passwordStdin: true,
				reader:        bytes.NewBuffer([]byte{10, 112, 97, 115, 115, 119, 111, 114, 100}),
			},
		},
		{
			name:       "gen key (key exists)",
			options:    genKeyOptions{},
			keysExist:  true,
			shouldFail: true,
		},
		{
			name: "gen key force (key exists)",
			options: genKeyOptions{
				force: true,
			},
			keysExist: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tempDir := t.TempDir()

			prvKeyName := filepath.Join(tempDir, "test.key")
			pubKeyName := filepath.Join(tempDir, "test.pub")

			if tt.keysExist {
				_, err := os.Create(prvKeyName)
				require.NoError(t, err, "Could not test existing keys or force because a file could not be created in the private key's place")
				_, err = os.Create(pubKeyName)
				require.NoError(t, err, "Could not test existing keys or force because a file could not be created in the public key's place")
			}

			err := tt.options.genKey(prvKeyName, pubKeyName)

			if tt.shouldFail {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)

			require.FileExists(t, prvKeyName, "private key did not generate")
			require.FileExists(t, pubKeyName, "public key did not generate")
		})
	}
}

func TestGetCredsOnlyConfiguredServices(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		registryAddress string
		registryMode    state.RegistryMode
		gitAddress      string
		wantKeys        []string
	}{
		{"none configured", "", state.RegistryModeNodePort, "", []string{}},
		{"internal registry configured", "127.0.0.1:30001", state.RegistryModeNodePort, "", []string{registryKey, registryReadKey}},
		{"external registry configured", "registry.example.com", state.RegistryModeExternal, "", []string{registryKey, registryReadKey}},
		{"git configured", "", state.RegistryModeNodePort, "https://git.example.com", []string{gitKey, gitReadKey}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := &state.State{
				RegistryInfo: state.RegistryInfo{
					Address:      tt.registryAddress,
					RegistryMode: tt.registryMode,
					PushPassword: "registry-push-password",
					PullPassword: "registry-pull-password",
				},
				GitServer: state.GitServerInfo{
					Address:      tt.gitAddress,
					PushPassword: "git-push-password",
					PullPassword: "git-pull-password",
				},
			}
			b, err := json.Marshal(s)
			require.NoError(t, err)
			c := &cluster.Cluster{Clientset: fake.NewClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: state.ZarfStateSecretName, Namespace: state.ZarfNamespaceName},
				Data:       map[string][]byte{state.ZarfStateDataKey: b},
			})}
			buf := new(bytes.Buffer)
			o := getCredsOptions{outputFormat: outputJSON, outputWriter: buf, cluster: c}
			if len(tt.wantKeys) == 0 {
				for _, format := range []outputFormat{outputJSON, outputYAML, outputTable} {
					o.outputFormat = format
					require.EqualError(t, o.run(ctx, nil), "no services configured")
					require.Empty(t, buf.String())
				}
			} else {
				require.NoError(t, o.run(ctx, nil))
				var credentials []credentialInfo
				require.NoError(t, json.Unmarshal(buf.Bytes(), &credentials))
				keys := make([]string, 0, len(credentials))
				for _, credential := range credentials {
					keys = append(keys, credential.GetCredsKey)
				}
				require.Equal(t, tt.wantKeys, keys)
			}

			for _, keyed := range []struct{ key, want string }{
				{registryKey, "registry-push-password"},
				{registryReadKey, "registry-pull-password"},
				{gitKey, "git-push-password"},
				{gitReadKey, "git-pull-password"},
				{"unknown", ""},
			} {
				buf.Reset()
				err := o.run(ctx, []string{keyed.key})
				if !slices.Contains(tt.wantKeys, keyed.key) {
					require.EqualError(t, err, "service \""+keyed.key+"\" not found")
					require.Empty(t, buf.String(), keyed.key)
				} else {
					require.NoError(t, err)
					require.Equal(t, keyed.want+"\n", buf.String(), keyed.key)
				}
			}
		})
	}
}

func TestRunWithRollback(t *testing.T) {
	t.Parallel()
	forwardErr := errors.New("forward failed")
	rollbackErr := errors.New("rollback failed")

	tests := []struct {
		name             string
		forward          error
		rollback         error
		wantRollbackCall bool
		wantErr          bool
		wantErrContains  string
	}{
		{
			name:             "forward succeeds, no rollback",
			forward:          nil,
			wantRollbackCall: false,
			wantErr:          false,
		},
		{
			name:             "forward fails, rollback succeeds",
			forward:          forwardErr,
			rollback:         nil,
			wantRollbackCall: true,
			wantErr:          true,
			wantErrContains:  "was rolled back to the previous credentials",
		},
		{
			name:             "forward fails, rollback fails",
			forward:          forwardErr,
			rollback:         rollbackErr,
			wantRollbackCall: true,
			wantErr:          true,
			wantErrContains:  "the cluster may be in an inconsistent state",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rollbackCalled := false
			err := runWithRollback(context.Background(), "registry",
				func() error { return tt.forward },
				func() error { rollbackCalled = true; return tt.rollback },
			)
			require.Equal(t, tt.wantRollbackCall, rollbackCalled)
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErrContains)
			// The original failure is always preserved in the returned error.
			require.ErrorIs(t, err, forwardErr)
			if tt.rollback != nil {
				require.ErrorIs(t, err, rollbackErr)
			}
		})
	}
}

// registryAuth reproduces the base64 auth string GenerateRegistryPullCreds writes for a pull user.
func registryAuth(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

// failFirstStateSave installs a reactor that fails only the first attempt to persist the Zarf state
// secret, letting later attempts (such as a rollback's save) succeed.
func failFirstStateSave(t *testing.T, c *cluster.Cluster) {
	t.Helper()
	fakeCS, ok := c.Clientset.(*fake.Clientset)
	require.True(t, ok)
	var stateSaves int
	fakeCS.PrependReactor("patch", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pa, ok := action.(k8stesting.PatchAction)
		if ok && pa.GetName() == state.ZarfStateSecretName {
			stateSaves++
			if stateSaves == 1 {
				return true, nil, errors.New("injected state save failure")
			}
		}
		return false, nil, nil
	})
}

// seedCredsCluster returns a fake cluster with a namespace holding a Zarf-managed secret named
// managedSecretName and the Zarf state secret populated from s.
func seedCredsCluster(ctx context.Context, t *testing.T, s *state.State, managedSecretName string) *cluster.Cluster {
	t.Helper()
	c := &cluster.Cluster{Clientset: fake.NewClientset()}

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test"}}
	_, err := c.Clientset.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
	require.NoError(t, err)

	managedSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      managedSecretName,
			Namespace: ns.Name,
			Labels:    map[string]string{state.ZarfManagedByLabel: "zarf"},
		},
	}
	_, err = c.Clientset.CoreV1().Secrets(ns.Name).Create(ctx, managedSecret, metav1.CreateOptions{})
	require.NoError(t, err)

	b, err := json.Marshal(s)
	require.NoError(t, err)
	stateSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      state.ZarfStateSecretName,
			Namespace: state.ZarfNamespaceName,
		},
		Data: map[string][]byte{state.ZarfStateDataKey: b},
	}
	_, err = c.Clientset.CoreV1().Secrets(state.ZarfNamespaceName).Create(ctx, stateSecret, metav1.CreateOptions{})
	require.NoError(t, err)

	return c
}

func externalRegistryState(pullPassword string) *state.State {
	return &state.State{
		RegistryInfo: state.RegistryInfo{
			RegistryMode: state.RegistryModeExternal,
			Address:      "registry.example.com",
			PullUsername: "pull-user",
			PullPassword: pullPassword,
			PushUsername: "push-user",
			PushPassword: "push-password",
		},
	}
}

func internalRegistryState(pullPassword string) *state.State {
	return &state.State{
		RegistryInfo: state.RegistryInfo{
			RegistryMode: state.RegistryModeNodePort,
			Address:      "127.0.0.1:31999",
			Port:         31999,
			PullUsername: "pull-user",
			PullPassword: pullPassword,
			PushUsername: "push-user",
			PushPassword: "push-password",
		},
	}
}

func TestUpdateRegistryCredsApplyState(t *testing.T) {
	t.Parallel()

	t.Run("external to external updates secrets and state", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		oldState := externalRegistryState("old-pull-password")
		newState := externalRegistryState("new-pull-password")
		c := seedCredsCluster(ctx, t, oldState, config.ZarfImagePullSecretName)

		o := &updateRegistryCredsOptions{confirm: true}
		require.NoError(t, o.applyState(ctx, c, newState, false))

		imageSecret, err := c.Clientset.CoreV1().Secrets("test").Get(ctx, config.ZarfImagePullSecretName, metav1.GetOptions{})
		require.NoError(t, err)
		require.Contains(t, string(imageSecret.Data[".dockerconfigjson"]), registryAuth("pull-user", "new-pull-password"))
		persistedState := loadRegistryState(ctx, t, c)
		require.Equal(t, state.RegistryModeExternal, persistedState.RegistryInfo.RegistryMode)
		require.Equal(t, "new-pull-password", persistedState.RegistryInfo.PullPassword)
	})

	t.Run("internal to external save failure rolls back without updating the internal registry", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		oldState := internalRegistryState("old-pull-password")
		newState := externalRegistryState("new-pull-password")
		c := seedCredsCluster(ctx, t, oldState, config.ZarfImagePullSecretName)
		failFirstStateSave(t, c)

		o := &updateRegistryCredsOptions{confirm: true}
		err := runWithRollback(ctx, "registry",
			func() error { return o.applyState(ctx, c, newState, false) },
			func() error { return o.applyState(ctx, c, oldState, false) },
		)
		require.ErrorContains(t, err, "was rolled back to the previous credentials")

		imageSecret, err := c.Clientset.CoreV1().Secrets("test").Get(ctx, config.ZarfImagePullSecretName, metav1.GetOptions{})
		require.NoError(t, err)
		dockerConfig := string(imageSecret.Data[".dockerconfigjson"])
		require.Contains(t, dockerConfig, registryAuth("pull-user", "old-pull-password"))
		require.NotContains(t, dockerConfig, registryAuth("pull-user", "new-pull-password"))
		require.Equal(t, state.RegistryModeNodePort, loadRegistryState(ctx, t, c).RegistryInfo.RegistryMode)
	})
}

func loadRegistryState(ctx context.Context, t *testing.T, c *cluster.Cluster) *state.State {
	t.Helper()
	s, err := c.LoadState(ctx)
	require.NoError(t, err)
	return s
}

func TestResolveRegistryUpdate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	registryService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: cluster.ZarfRegistryName, Namespace: state.ZarfNamespaceName},
		Spec: corev1.ServiceSpec{
			Type:  corev1.ServiceTypeNodePort,
			Ports: []corev1.ServicePort{{Port: cluster.ZarfRegistryPort, NodePort: 31999}},
		},
	}
	c := &cluster.Cluster{Clientset: fake.NewClientset(registryService)}

	t.Run("does nothing when the URL is unchanged", func(t *testing.T) {
		given := state.RegistryInfo{PullUsername: "pull-user"}
		resolved, err := resolveRegistryUpdate(ctx, c, state.RegistryInfo{}, given, false)
		require.NoError(t, err)
		require.Equal(t, given, resolved)
	})

	t.Run("rejects an empty URL", func(t *testing.T) {
		_, err := resolveRegistryUpdate(ctx, c, state.RegistryInfo{}, state.RegistryInfo{}, true)
		require.EqualError(t, err, "--registry-url cannot be explicitly empty")
	})

	for _, address := range []string{"http://localhost:31999", "https://registry.example.com"} {
		t.Run("rejects URL scheme "+address, func(t *testing.T) {
			_, err := resolveRegistryUpdate(ctx, c, state.RegistryInfo{}, state.RegistryInfo{Address: address}, true)
			require.EqualError(t, err, "--registry-url must be a valid OCI registry address without a URL scheme")
		})
	}

	t.Run("resolves mode and port while preserving credentials", func(t *testing.T) {
		given := state.RegistryInfo{
			Address:      "localhost:31999",
			PullUsername: "pull-user",
			PullPassword: "pull-password",
		}
		resolved, err := resolveRegistryUpdate(ctx, c, state.RegistryInfo{RegistryMode: state.RegistryModeExternal}, given, true)
		require.NoError(t, err)
		require.Equal(t, state.RegistryModeNodePort, resolved.RegistryMode)
		require.Equal(t, 31999, resolved.Port)
		require.Equal(t, state.MTLSStrategyNone, resolved.MTLSStrategy)
		require.Equal(t, given.PullUsername, resolved.PullUsername)
		require.Equal(t, given.PullPassword, resolved.PullPassword)
	})

	t.Run("resolves proxy access with managed mTLS", func(t *testing.T) {
		proxyService := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: cluster.ZarfRegistryName, Namespace: state.ZarfNamespaceName},
			Spec: corev1.ServiceSpec{
				Type:  corev1.ServiceTypeClusterIP,
				Ports: []corev1.ServicePort{{Port: cluster.ZarfRegistryPort}},
			},
		}
		proxy := &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{Name: "zarf-registry-proxy", Namespace: state.ZarfNamespaceName},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				HostNetwork: true,
				Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{
					ContainerPort: 5000,
				}}}},
			}}},
		}
		proxyCluster := &cluster.Cluster{Clientset: fake.NewClientset(proxyService, proxy)}

		resolved, err := resolveRegistryUpdate(ctx, proxyCluster,
			state.RegistryInfo{RegistryMode: state.RegistryModeExternal},
			state.RegistryInfo{Address: "localhost:5000"},
			true,
		)
		require.NoError(t, err)
		require.Equal(t, state.RegistryModeProxy, resolved.RegistryMode)
		require.Equal(t, 5000, resolved.Port)
		require.Equal(t, state.MTLSStrategyZarfManaged, resolved.MTLSStrategy)
	})

	t.Run("internal to external requires push credentials", func(t *testing.T) {
		_, err := resolveRegistryUpdate(ctx, c,
			state.RegistryInfo{RegistryMode: state.RegistryModeNodePort},
			state.RegistryInfo{Address: "localhost:31777"},
			true,
		)
		require.EqualError(t, err, "--registry-push-username and --registry-push-password are required when switching to an external registry")
	})

	t.Run("internal to external defaults pull credentials to push credentials", func(t *testing.T) {
		given := state.RegistryInfo{
			Address:      "localhost:31777",
			PushUsername: "external-user",
			PushPassword: "external-password",
		}
		resolved, err := resolveRegistryUpdate(ctx, c,
			state.RegistryInfo{RegistryMode: state.RegistryModeNodePort},
			given,
			true,
		)
		require.NoError(t, err)
		require.Equal(t, state.RegistryModeExternal, resolved.RegistryMode)
		require.Zero(t, resolved.Port)
		require.Equal(t, state.MTLSStrategyNone, resolved.MTLSStrategy)
		require.Equal(t, given.PushUsername, resolved.PullUsername)
		require.Equal(t, given.PushPassword, resolved.PullPassword)
	})

	t.Run("internal to external rejects incomplete pull credentials", func(t *testing.T) {
		_, err := resolveRegistryUpdate(ctx, c,
			state.RegistryInfo{RegistryMode: state.RegistryModeNodePort},
			state.RegistryInfo{
				Address:      "localhost:31777",
				PushUsername: "external-user",
				PushPassword: "external-password",
				PullUsername: "pull-user",
			},
			true,
		)
		require.EqualError(t, err, "--registry-pull-username and --registry-pull-password must be provided together")
	})
}

func externalGitState(pullPassword string) *state.State {
	return &state.State{
		GitServer: state.GitServerInfo{
			Address:      "https://git.example.com",
			PullUsername: "pull-user",
			PullPassword: pullPassword,
			PushUsername: "push-user",
			PushPassword: "push-password",
		},
	}
}

func loadGitPullPassword(ctx context.Context, t *testing.T, c *cluster.Cluster) string {
	t.Helper()
	s, err := c.LoadState(ctx)
	require.NoError(t, err)
	return s.GitServer.PullPassword
}

func TestUpdateGitCredsApplyState(t *testing.T) {
	t.Parallel()

	t.Run("external git server updates secrets and state", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		oldState := externalGitState("old-pull-password")
		newState := externalGitState("new-pull-password")
		c := seedCredsCluster(ctx, t, oldState, config.ZarfGitServerSecretName)

		o := &updateGitCredsOptions{}
		require.NoError(t, o.applyState(ctx, c, oldState, newState))

		gitSecret, err := c.Clientset.CoreV1().Secrets("test").Get(ctx, config.ZarfGitServerSecretName, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, "new-pull-password", gitSecret.StringData["password"])
		require.Equal(t, "new-pull-password", loadGitPullPassword(ctx, t, c))
	})

	t.Run("save failure rolls back to previous credentials", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		oldState := externalGitState("old-pull-password")
		newState := externalGitState("new-pull-password")
		c := seedCredsCluster(ctx, t, oldState, config.ZarfGitServerSecretName)

		// Fail only the first attempt to persist state so the forward pass fails after the git pull
		// secrets have already been rewritten, then let the rollback's save succeed.
		failFirstStateSave(t, c)

		o := &updateGitCredsOptions{}
		err := runWithRollback(ctx, "git server",
			func() error { return o.applyState(ctx, c, oldState, newState) },
			func() error { return o.applyState(ctx, c, newState, oldState) },
		)
		require.ErrorContains(t, err, "was rolled back to the previous credentials")

		gitSecret, err := c.Clientset.CoreV1().Secrets("test").Get(ctx, config.ZarfGitServerSecretName, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, "old-pull-password", gitSecret.StringData["password"])
		require.Equal(t, "old-pull-password", loadGitPullPassword(ctx, t, c))
	})
}
