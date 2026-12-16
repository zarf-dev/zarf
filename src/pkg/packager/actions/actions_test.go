// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package actions

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	texttemplate "text/template"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/template"
	"github.com/zarf-dev/zarf/src/pkg/utils"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/pkg/variables"
)

func TestWaitActionDoesNotLogExpandedCredentials(t *testing.T) {
	const credential = "test-git-credential"
	var output bytes.Buffer
	l, err := logger.NewWithOptions(logger.WithLevel(logger.Info), logger.WithFormat(logger.FormatJSON), logger.WithDestination(&output))
	require.NoError(t, err)
	ctx := WithWaitProgress(logger.WithContext(t.Context(), l))
	seconds := 1
	network := api.ActionWaitNetwork{Protocol: "{{ .State.Git.PushPassword }}", Address: "127.0.0.1:1"}
	action := api.Action{Wait: &api.ActionWait{Network: &network}, EnableTemplating: true, MaxTotalSeconds: &seconds, Description: "Check Git endpoint"}
	err = Run(ctx, t.TempDir(), []api.Action{action}, RunOptions{
		VariableConfig: &variables.VariableConfig{},
		StateAccess: template.StateAccess{
			State:      &state.State{GitServer: state.GitServerInfo{PushPassword: credential}},
			AccessKeys: []api.StateAccessKey{api.StateAccessGitCredentials},
		},
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "network wait failed")
	require.NotContains(t, err.Error(), credential)
	require.Contains(t, output.String(), `"event":"started"`)
	require.NotContains(t, output.String(), `"event":"completed"`)
	require.Contains(t, output.String(), "Check Git endpoint")
	require.NotContains(t, output.String(), credential)
}

func TestWaitActionProgressIsOptIn(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	wait := &api.ActionWait{Network: &api.ActionWaitNetwork{Protocol: "http", Address: strings.TrimPrefix(server.URL, "http://")}}
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			var output bytes.Buffer
			l, err := logger.NewWithOptions(logger.WithLevel(logger.Info), logger.WithFormat(logger.FormatJSON), logger.WithDestination(&output))
			require.NoError(t, err)
			ctx := logger.WithContext(t.Context(), l)
			if enabled {
				ctx = WithWaitProgress(ctx)
			}
			require.NoError(t, Run(ctx, t.TempDir(), []api.Action{{Wait: wait}, {Cmd: "exit 0"}}, RunOptions{}))

			if !enabled {
				require.Empty(t, output.String())
				return
			}
			lines := strings.Split(strings.TrimSpace(output.String()), "\n")
			require.Len(t, lines, 2)
			require.Contains(t, lines[0], `"level":"INFO","msg":"verification"`)
			require.Contains(t, lines[0], `"event":"started"`)
			require.Contains(t, lines[1], `"level":"INFO","msg":"verification"`)
			require.Contains(t, lines[1], `"event":"completed"`)
		})
	}
}

func TestHTTPWaitActionFailureShowsOriginAfterTemplating(t *testing.T) {
	const credential = "test-git-credential"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	seconds := 1
	address := strings.TrimPrefix(server.URL, "http://") + "/health?token={{ .State.Git.PushPassword }}"
	action := api.Action{
		Wait:             &api.ActionWait{Network: &api.ActionWaitNetwork{Protocol: "http", Address: address}},
		EnableTemplating: true,
		MaxTotalSeconds:  &seconds,
	}
	err := Run(t.Context(), t.TempDir(), []api.Action{action}, RunOptions{
		VariableConfig: &variables.VariableConfig{},
		StateAccess: template.StateAccess{
			State:      &state.State{GitServer: state.GitServerInfo{PushPassword: credential}},
			AccessKeys: []api.StateAccessKey{api.StateAccessGitCredentials},
		},
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, server.URL)
	require.NotContains(t, err.Error(), "/health")
	require.NotContains(t, err.Error(), credential)
}

func TestRunActionPreservesFailureCause(t *testing.T) {
	for _, seconds := range []int{0, 5} {
		t.Run(fmt.Sprintf("timeout=%d", seconds), func(t *testing.T) {
			err := Run(t.Context(), t.TempDir(), []api.Action{{Cmd: "echo hello"}}, RunOptions{
				DefaultConfig:  api.ActionDefaults{Dir: "missing", MaxTotalSeconds: seconds, Retries: 1, Silent: true},
				VariableConfig: &variables.VariableConfig{},
			})
			require.ErrorIs(t, err, os.ErrNotExist)
			require.ErrorContains(t, err, "failed after 1 retries")
		})
	}
}

func TestRunActionRedactsTemplateError(t *testing.T) {
	action := api.Action{
		Cmd:              "{{ .UnknownField }}",
		Description:      "Render command",
		EnableTemplating: true,
	}
	err := Run(t.Context(), t.TempDir(), []api.Action{action}, RunOptions{
		VariableConfig: &variables.VariableConfig{},
	})
	require.EqualError(t, err, "could not template cmd Render command")
	var cause texttemplate.ExecError
	require.ErrorAs(t, err, &cause)
}

func TestRunActionLogsRetryError(t *testing.T) {
	var output bytes.Buffer
	l, err := logger.NewWithOptions(logger.WithLevel(logger.Debug), logger.WithFormat(logger.FormatJSON), logger.WithDestination(&output))
	require.NoError(t, err)
	ctx := logger.WithContext(t.Context(), l)
	err = Run(ctx, t.TempDir(), []api.Action{{Cmd: "exit 7"}}, RunOptions{
		DefaultConfig:  api.ActionDefaults{Retries: 1, Silent: true},
		VariableConfig: &variables.VariableConfig{},
	})
	require.Error(t, err)
	require.Contains(t, output.String(), `"retriesRemaining":1`)
	require.Contains(t, output.String(), `"error":"exit status 7"`)
	require.NotContains(t, output.String(), `"retriesRemaining":0`)
}

func TestRunActionPreservesContextError(t *testing.T) {
	run := func(ctx context.Context) error {
		return Run(ctx, t.TempDir(), []api.Action{{Cmd: "echo hello"}}, RunOptions{
			DefaultConfig:  api.ActionDefaults{MaxTotalSeconds: 5, Silent: true},
			VariableConfig: &variables.VariableConfig{},
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, run(ctx), context.Canceled)

	ctx, cancel = context.WithTimeout(t.Context(), -time.Second)
	defer cancel()
	require.ErrorIs(t, run(ctx), context.DeadlineExceeded)
}

func Test_actionCmdMutation(t *testing.T) {
	zarfCmd, err := utils.GetFinalExecutableCommand()
	require.NoError(t, err)
	tests := []struct {
		name      string
		cmd       string
		shellPref api.Shell
		goos      string
		want      string
		wantErr   error
	}{
		{
			name:      "linux without zarf",
			cmd:       "echo \"this is zarf\"",
			shellPref: api.Shell{},
			goos:      "linux",
			want:      "echo \"this is zarf\"",
			wantErr:   nil,
		},
		{
			name:      "linux including zarf",
			cmd:       "./zarf deploy",
			shellPref: api.Shell{},
			goos:      "linux",
			want:      fmt.Sprintf("%s deploy", zarfCmd),
			wantErr:   nil,
		},
		{
			name:      "windows including zarf",
			cmd:       "./zarf deploy",
			shellPref: api.Shell{},
			goos:      "windows",
			want:      fmt.Sprintf("%s deploy", zarfCmd),
			wantErr:   nil,
		},
		{
			name:      "windows env",
			cmd:       "echo ${ZARF_VAR_ENV1}",
			shellPref: api.Shell{},
			goos:      "windows",
			want:      "echo $Env:ZARF_VAR_ENV1",
			wantErr:   nil,
		},
		{
			name: "windows env pwsh",
			cmd:  "echo ${ZARF_VAR_ENV1}",
			shellPref: api.Shell{
				Windows: "pwsh",
			},
			goos:    "windows",
			want:    "echo $Env:ZARF_VAR_ENV1",
			wantErr: nil,
		},
		{
			name: "windows env powershell",
			cmd:  "echo ${ZARF_VAR_ENV1}",
			shellPref: api.Shell{
				Windows: "powershell",
			},
			goos:    "windows",
			want:    "echo $Env:ZARF_VAR_ENV1",
			wantErr: nil,
		},
		{
			name:      "windows multiple env",
			cmd:       "echo ${ZARF_VAR_ENV1} ${ZARF_VAR_ENV2}",
			shellPref: api.Shell{},
			goos:      "windows",
			want:      "echo $Env:ZARF_VAR_ENV1 $Env:ZARF_VAR_ENV2",
			wantErr:   nil,
		},
		{
			name:      "windows constants",
			cmd:       "echo ${ZARF_CONST_ENV1}",
			shellPref: api.Shell{},
			goos:      "windows",
			want:      "echo $Env:ZARF_CONST_ENV1",
			wantErr:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := actionCmdMutation(tt.cmd, tt.shellPref, tt.goos)
			require.Equal(t, tt.wantErr, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func Test_parseAndSetValue(t *testing.T) {
	tests := []struct {
		name     string
		output   string
		setValue api.SetValue
		expect   value.Values
	}{
		{
			name:   "string type sets value directly",
			output: "my-string-value",
			setValue: api.SetValue{
				Key:  ".key1",
				Type: api.SetValueString,
			},
			expect: value.Values{"key1": "my-string-value"},
		},
		{
			name:   "json type parses object",
			output: `{"myKey":"myValue"}`,
			setValue: api.SetValue{
				Key:  ".json",
				Type: api.SetValueJSON,
			},
			expect: value.Values{"json": map[string]any{"myKey": "myValue"}},
		},
		{
			name:   "json type parses nested object",
			output: `{"outer":{"inner":"value"}}`,
			setValue: api.SetValue{
				Key:  ".nested",
				Type: api.SetValueJSON,
			},
			expect: value.Values{"nested": map[string]any{"outer": map[string]any{"inner": "value"}}},
		},
		{
			name:   "json type parses array",
			output: `[1,2,3]`,
			setValue: api.SetValue{
				Key:  ".array",
				Type: api.SetValueJSON,
			},
			expect: value.Values{"array": []any{float64(1), float64(2), float64(3)}},
		},
		{
			name:   "yaml type parses simple object",
			output: "myKey: myValue",
			setValue: api.SetValue{
				Key:  ".yaml",
				Type: api.SetValueYAML,
			},
			expect: value.Values{"yaml": map[string]any{"myKey": "myValue"}},
		},
		{
			name: "yaml type parses nested object",
			output: `outer:
  inner: value`,
			setValue: api.SetValue{
				Key:  ".nested",
				Type: api.SetValueYAML,
			},
			expect: value.Values{"nested": map[string]any{"outer": map[string]any{"inner": "value"}}},
		},
		{
			name: "yaml type parses array",
			output: `- item1
- item2
- item3`,
			setValue: api.SetValue{
				Key:  ".array",
				Type: api.SetValueYAML,
			},
			expect: value.Values{"array": []any{"item1", "item2", "item3"}},
		},
		{
			name:   "sets value at nested path",
			output: "nested-value",
			setValue: api.SetValue{
				Key:  ".app.config.value",
				Type: api.SetValueString,
			},
			expect: value.Values{
				"app": map[string]any{
					"config": map[string]any{
						"value": "nested-value",
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			vals := make(value.Values)

			err := parseAndSetValue(tt.output, tt.setValue, vals)
			require.NoError(t, err)
			require.Equal(t, tt.expect, vals)
		})
	}
}

func Test_templateString(t *testing.T) {
	t.Parallel()
	templates := map[string]*variables.TextTemplate{
		"###ZARF_VAR_NAME###":      {Value: "agent-hook"},
		"###ZARF_VAR_NAMESPACE###": {Value: "zarf"},
		"###ZARF_CONST_FOO###":     {Value: "bar"},
	}

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "no variables",
			input:    "app=podinfo",
			expected: "app=podinfo",
		},
		{
			name:     "shell-style var syntax",
			input:    "app=${ZARF_VAR_NAME}",
			expected: "app=agent-hook",
		},
		{
			name:     "shell-style const syntax",
			input:    "${ZARF_CONST_FOO}",
			expected: "bar",
		},
		{
			name:     "multiple variables",
			input:    "${ZARF_VAR_NAME} in ${ZARF_VAR_NAMESPACE}",
			expected: "agent-hook in zarf",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "no match",
			input:    "${ZARF_VAR_UNKNOWN}",
			expected: "${ZARF_VAR_UNKNOWN}",
		},
		{
			name:     "bare dollar sign var syntax",
			input:    "app=$ZARF_VAR_NAME",
			expected: "app=agent-hook",
		},
		{
			name:     "bare dollar sign multiple variables",
			input:    "$ZARF_VAR_NAME in $ZARF_VAR_NAMESPACE",
			expected: "agent-hook in zarf",
		},
		{
			name:     "mixed syntax",
			input:    "${ZARF_VAR_NAME} in $ZARF_VAR_NAMESPACE",
			expected: "agent-hook in zarf",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := templateString(tt.input, templates)
			require.Equal(t, tt.expected, got)
		})
	}
}

func Test_parseAndSetValue_Errors(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		setValue  api.SetValue
		errSubstr string
	}{
		{
			name:   "json parse error",
			output: `{invalid json}`,
			setValue: api.SetValue{
				Key:  ".json",
				Type: api.SetValueJSON,
			},
			errSubstr: "failed to parse JSON",
		},
		{
			name:   "yaml parse error",
			output: "invalid: yaml: with: bad: indentation",
			setValue: api.SetValue{
				Key:  ".yaml",
				Type: api.SetValueYAML,
			},
			errSubstr: "failed to parse YAML",
		},
		{
			name:   "invalid path format",
			output: "value",
			setValue: api.SetValue{
				Key:  "no-leading-dot",
				Type: api.SetValueString,
			},
			errSubstr: "invalid path format",
		},
		{
			name:   "unknown setValue type",
			output: "value",
			setValue: api.SetValue{
				Key:  ".key",
				Type: "unknown",
			},
			errSubstr: "unknown setValue type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			vals := make(value.Values)

			err := parseAndSetValue(tt.output, tt.setValue, vals)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errSubstr)
		})
	}
}
