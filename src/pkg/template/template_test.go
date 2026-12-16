// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package template provides functions for applying go-templates within Zarf.
package template

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/logger"
	"github.com/zarf-dev/zarf/src/pkg/pki"
	"github.com/zarf-dev/zarf/src/pkg/state"
	"github.com/zarf-dev/zarf/src/pkg/value"
	"github.com/zarf-dev/zarf/src/pkg/variables"
)

func TestApply_LogsOmitValues(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ctx := logger.WithContext(t.Context(), slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	result, err := Apply(ctx, "credential-canary", nil)
	require.NoError(t, err)
	require.Equal(t, "credential-canary", result)
	require.Contains(t, logs.String(), "applying templates")
	require.NotContains(t, logs.String(), "credential-canary")
}

func TestNewObjects(t *testing.T) {
	values := value.Values{
		"app": map[string]any{
			"name": "test-app",
			"port": 8080,
		},
	}

	objects := NewObjects(values)

	require.Contains(t, objects, objectKeyValues)
	require.Equal(t, values, objects[objectKeyValues])
}

func TestObjects_WithValues(t *testing.T) {
	tests := []struct {
		name     string
		values   value.Values
		expected value.Values
	}{
		{
			name: "basic values",
			values: value.Values{
				"database": map[string]any{
					"host": "localhost",
					"port": 5432,
				},
			},
			expected: value.Values{
				"database": map[string]any{
					"host": "localhost",
					"port": 5432,
				},
			},
		},
		{
			name: "complex nested values",
			values: value.Values{
				"app": map[string]any{
					"name": "test-app",
					"config": map[string]any{
						"database": map[string]any{
							"host": "db.example.com",
							"port": 3306,
						},
						"cache": map[string]any{
							"enabled": true,
							"ttl":     300,
						},
					},
				},
			},
			expected: value.Values{
				"app": map[string]any{
					"name": "test-app",
					"config": map[string]any{
						"database": map[string]any{
							"host": "db.example.com",
							"port": 3306,
						},
						"cache": map[string]any{
							"enabled": true,
							"ttl":     300,
						},
					},
				},
			},
		},
		{
			name:     "empty values",
			values:   value.Values{},
			expected: value.Values{},
		},
		{
			name: "single string value",
			values: value.Values{
				"message": "hello world",
			},
			expected: value.Values{
				"message": "hello world",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make(Objects)
			result := objects.WithValues(tt.values)
			require.Equal(t, tt.expected, result[objectKeyValues])
		})
	}
}

func TestObjects_WithPackage(t *testing.T) {
	tests := []struct {
		name         string
		pkg          api.Package
		expectedType any
	}{
		{
			name:         "v1alpha1 package",
			expectedType: v1alpha1.ZarfPackage{},
			pkg: convert.PackageFromV1alpha1(v1alpha1.ZarfPackage{
				APIVersion: v1alpha1.APIVersion,
				Metadata:   v1alpha1.ZarfMetadata{Name: "test-package", Version: "1.0.0"},
				Build:      v1alpha1.ZarfBuildData{User: "test-user", Architecture: "amd64"},
				Constants: []v1alpha1.Constant{
					{Name: "APP_NAME", Value: "my-app"},
				},
			}),
		},
		{
			name:         "v1beta1 package",
			expectedType: v1beta1.Package{},
			pkg: convert.PackageFromV1beta1(v1beta1.Package{
				APIVersion: v1beta1.APIVersion,
				Metadata:   v1beta1.PackageMetadata{Name: "test-package", Version: "1.0.0"},
			}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make(Objects)
			result := objects.WithPackage(tt.pkg)
			require.IsType(t, tt.expectedType, result[objectKeyPackage])

			output, err := Apply(context.Background(), "{{ .Pkg.APIVersion }}|{{ .Pkg.Metadata.Name }}", result)
			require.NoError(t, err)
			require.Equal(t, tt.pkg.GetAPIVersion()+"|test-package", output)
		})
	}
}

func TestObjects_WithComponent(t *testing.T) {
	tests := []struct {
		name         string
		pkg          api.Package
		comp         api.Component
		expectedType any
		template     string
		expected     string
	}{
		{
			name:         "v1alpha1 component",
			expectedType: v1alpha1.ZarfComponent{},
			pkg: convert.PackageFromV1alpha1(v1alpha1.ZarfPackage{
				APIVersion: v1alpha1.APIVersion,
			}),
			comp: api.Component{
				Name: "my-comp",
				Images: []api.Image{
					{Name: "nginx:alpine"},
				},
			},
			template: "{{ .Component.Name }}|{{ index .Component.GetImages 0 }}",
			expected: "my-comp|nginx:alpine",
		},
		{
			name:         "v1beta1 component",
			expectedType: v1beta1.Component{},
			pkg: convert.PackageFromV1beta1(v1beta1.Package{
				APIVersion: v1beta1.APIVersion,
			}),
			comp: api.Component{
				Name: "web-server",
				Images: []api.Image{
					{ID: "web-img", Name: "ghcr.io/zarf-dev/agent:1.2.3"},
				},
			},
			template: `{{ .Component.Name }}|{{ (.Component.GetImageByID "web-img").Reference }}|{{ (.Component.GetImageByID "web-img").Tag }}`,
			expected: "web-server|ghcr.io/zarf-dev/agent:1.2.3|1.2.3",
		},
		{
			name: "empty component does not add key",
			pkg: convert.PackageFromV1beta1(v1beta1.Package{
				APIVersion: v1beta1.APIVersion,
			}),
			comp: api.Component{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make(Objects)
			result := objects.WithComponent(tt.comp, tt.pkg)
			if tt.expectedType == nil {
				_, exists := result[objectKeyComponent]
				require.False(t, exists)
				return
			}
			require.IsType(t, tt.expectedType, result[objectKeyComponent])

			output, err := Apply(context.Background(), tt.template, result)
			require.NoError(t, err)
			require.Equal(t, tt.expected, output)
		})
	}
}

func TestObjects_WithConstants(t *testing.T) {
	tests := []struct {
		name      string
		constants []api.Constant
		expected  map[string]string
	}{
		{
			name: "multiple constants",
			constants: []api.Constant{
				{Name: "APP_NAME", Value: "my-app"},
				{Name: "VERSION", Value: "1.2.3"},
				{Name: "NAMESPACE", Value: "default"},
			},
			expected: map[string]string{
				"APP_NAME":  "my-app",
				"VERSION":   "1.2.3",
				"NAMESPACE": "default",
			},
		},
		{
			name:      "empty constants",
			constants: nil,
			expected:  map[string]string{},
		},
		{
			name: "single constant",
			constants: []api.Constant{
				{Name: "ENVIRONMENT", Value: "production"},
			},
			expected: map[string]string{
				"ENVIRONMENT": "production",
			},
		},
		{
			name: "constants with special characters",
			constants: []api.Constant{
				{Name: "DB_URL", Value: "postgresql://user:pass@localhost:5432/db"},
				{Name: "API_KEY", Value: "abc123-def456-ghi789"},
			},
			expected: map[string]string{
				"DB_URL":  "postgresql://user:pass@localhost:5432/db",
				"API_KEY": "abc123-def456-ghi789",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make(Objects)
			result := objects.WithConstants(tt.constants)
			require.Equal(t, tt.expected, result[objectKeyConstants])
		})
	}
}

func TestObjects_WithVariables(t *testing.T) {
	tests := []struct {
		name      string
		variables variables.SetVariableMap
		expected  map[string]string
	}{
		{
			name: "multiple variables",
			variables: variables.SetVariableMap{
				"DB_HOST": {Value: "localhost"},
				"DB_PORT": {Value: "5432"},
				"DB_NAME": {Value: "testdb"},
			},
			expected: map[string]string{
				"DB_HOST": "localhost",
				"DB_PORT": "5432",
				"DB_NAME": "testdb",
			},
		},
		{
			name:      "empty variables",
			variables: variables.SetVariableMap{},
			expected:  map[string]string{},
		},
		{
			name: "single variable",
			variables: variables.SetVariableMap{
				"SERVICE_NAME": {Value: "web-service"},
			},
			expected: map[string]string{
				"SERVICE_NAME": "web-service",
			},
		},
		{
			name: "variables with complex values",
			variables: variables.SetVariableMap{
				"CONFIG_JSON": {Value: `{"enabled": true, "timeout": 30}`},
				"SECRET_KEY":  {Value: "very-secret-key-123"},
			},
			expected: map[string]string{
				"CONFIG_JSON": `{"enabled": true, "timeout": 30}`,
				"SECRET_KEY":  "very-secret-key-123",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make(Objects)
			result := objects.WithVariables(tt.variables)
			require.Equal(t, tt.expected, result[objectKeyVariables])
		})
	}
}

func TestApply(t *testing.T) {
	tests := []struct {
		name     string
		s        string
		objects  Objects
		expected string
		wantErr  bool
	}{
		{
			name: "simple variable substitution",
			s:    "echo {{ .Values.app.name }}",
			objects: Objects{
				objectKeyValues: value.Values{
					"app": map[string]any{"name": "test-app"},
				},
			},
			expected: "echo test-app",
		},
		{
			name: "multiple variables",
			s:    "kubectl create deployment {{ .Values.app.name }} --image={{ .Values.app.image }}:{{ .Values.app.tag }}",
			objects: Objects{
				objectKeyValues: value.Values{
					"app": map[string]any{
						"name":  "my-app",
						"image": "nginx",
						"tag":   "latest",
					},
				},
			},
			expected: "kubectl create deployment my-app --image=nginx:latest",
		},
		{
			name: "using constants",
			s:    "echo {{ .Constants.NAMESPACE }}",
			objects: Objects{
				objectKeyConstants: map[string]string{
					"NAMESPACE": "production",
				},
			},
			expected: "echo production",
		},
		{
			name: "using variables",
			s:    "connect to {{ .Variables.DB_HOST }}:{{ .Variables.DB_PORT }}",
			objects: Objects{
				objectKeyVariables: map[string]string{
					"DB_HOST": "localhost",
					"DB_PORT": "5432",
				},
			},
			expected: "connect to localhost:5432",
		},
		{
			name: "sprig functions",
			s:    "echo {{ .Values.name | upper }}",
			objects: Objects{
				objectKeyValues: value.Values{
					"name": "hello world",
				},
			},
			expected: "echo HELLO WORLD",
		},
		{
			name: "package GetComponent lookup",
			s:    `image {{ index (.Pkg.GetComponent "web").Images 0 }}`,
			objects: Objects{
				objectKeyPackage: v1alpha1.ZarfPackage{
					Components: []v1alpha1.ZarfComponent{
						{Name: "web", Images: []string{"nginx:latest"}},
					},
				},
			},
			expected: "image nginx:latest",
		},
		{
			name: "package GetComponent missing component errors",
			s:    `image {{ (.Pkg.GetComponent "absent").Name }}`,
			objects: Objects{
				objectKeyPackage: v1alpha1.ZarfPackage{
					Components: []v1alpha1.ZarfComponent{
						{Name: "web"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "component direct lookup",
			s:    `component {{ .Component.Name }} has image {{ (.Component.GetImageByID "web").Reference }}`,
			objects: Objects{
				objectKeyComponent: v1beta1.Component{
					Name: "web-component",
					ComponentSpec: v1beta1.ComponentSpec{
						Images: []v1beta1.Image{
							{ID: "web", Name: "nginx:1.25"},
						},
					},
				},
			},
			expected: "component web-component has image nginx:1.25",
		},
		{
			name:    "invalid template syntax",
			s:       "echo {{ .Values.missing",
			objects: Objects{},
			wantErr: true,
		},
		{
			name: "missing field returns error",
			s:    "echo {{ .Values.missing.field }}",
			objects: Objects{
				objectKeyValues: value.Values{},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			result, err := Apply(ctx, tt.s, tt.objects)

			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.expected, result)
		})
	}
}

// TestFuncMap_UnsafeSprigFunctionsRemoved pins the set of sprig functions
// deliberately stripped from the template engine. Re-adding any of these
// reintroduces a host-side-effect or exfiltration channel that Zarf packages
// (including untrusted ones) must not reach.
func TestFuncMap_UnsafeSprigFunctionsRemoved(t *testing.T) {
	m := funcMap()
	for _, name := range []string{"env", "expandenv", "getHostByName"} {
		_, present := m[name]
		require.False(t, present, "sprig function %q must not be registered in funcMap", name)
	}
}

// TestApply_UnsafeSprigFunctionsRejected verifies that templates invoking the
// stripped functions fail at parse time rather than silently skipping or
// executing. This is the end-to-end regression guard for the funcMap stripping.
func TestApply_UnsafeSprigFunctionsRejected(t *testing.T) {
	tests := []struct {
		name string
		tmpl string
	}{
		{name: "env", tmpl: `{{ env "PATH" }}`},
		{name: "expandenv", tmpl: `{{ expandenv "$PATH" }}`},
		{name: "getHostByName", tmpl: `{{ getHostByName "localhost" }}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			_, err := Apply(ctx, tt.tmpl, Objects{})
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.name)
			require.Contains(t, err.Error(), "not defined")
		})
	}
}

func TestApplyToFile(t *testing.T) {
	tests := []struct {
		name     string
		testCase string
		objects  Objects
	}{
		{
			name:     "simple file template",
			testCase: "configmap",
			objects: Objects{
				objectKeyValues: value.Values{
					"app": map[string]any{
						"name": "my-config",
						"port": 8080,
					},
				},
			},
		},
		{
			name:     "using constants in file",
			testCase: "constants",
			objects: Objects{
				objectKeyConstants: map[string]string{
					"NAMESPACE": "production",
					"VERSION":   "1.0.0",
				},
			},
		},
		{
			name:     "complex nested values in file",
			testCase: "deployment",
			objects: Objects{
				objectKeyValues: value.Values{
					"app": map[string]any{
						"name":      "my-deployment",
						"namespace": "production",
						"replicas":  3,
					},
				},
			},
		},
		{
			name:     "basic sprig functions",
			testCase: "sprig-basic",
			objects: Objects{
				objectKeyValues: value.Values{
					"name":    "hello",
					"message": "hello world",
					"numbers": []int{1, 2, 3},
					"text":    "hello",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			tempDir := t.TempDir()

			// Build file paths
			inputFile := filepath.Join("testdata", tt.testCase, "input.yaml")
			expectedFile := filepath.Join("testdata", tt.testCase, "expected.yaml")
			dstFile := filepath.Join(tempDir, "output.yaml")

			// Apply template using testdata file
			err := ApplyToFile(ctx, inputFile, dstFile, tt.objects)
			require.NoError(t, err)

			// Read expected output
			expectedContent, err := os.ReadFile(expectedFile)
			require.NoError(t, err)

			// Read actual output and compare
			result, err := os.ReadFile(dstFile)
			require.NoError(t, err)
			require.Equal(t, string(expectedContent), string(result))
		})
	}
}

func TestApplyToFile_Errors(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()

	tests := []struct {
		name    string
		srcFile string
		dstFile string
		objects Objects
	}{
		{
			name:    "source file does not exist",
			srcFile: filepath.Join(tempDir, "nonexistent.yaml"),
			dstFile: filepath.Join(tempDir, "output.yaml"),
			objects: Objects{},
		},
		{
			name:    "destination directory does not exist",
			srcFile: filepath.Join(tempDir, "template.yaml"),
			dstFile: "/nonexistent/dir/output.yaml",
			objects: Objects{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create source file if the test isn't about missing source
			if tt.name != "source file does not exist" {
				err := os.WriteFile(tt.srcFile, []byte("test content"), 0644)
				require.NoError(t, err)
			}

			err := ApplyToFile(ctx, tt.srcFile, tt.dstFile, tt.objects)
			require.Error(t, err)
		})
	}
}

func TestApplyToFile_InvalidTemplate(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()

	// Use testdata file with invalid template syntax
	srcFile := filepath.Join("testdata", "invalid", "input.yaml")
	dstFile := filepath.Join(tempDir, "output.yaml")

	err := ApplyToFile(ctx, srcFile, dstFile, Objects{})
	require.Error(t, err)
}

func TestApplyToFile_SprigFunctions(t *testing.T) {
	tests := []struct {
		name     string
		testCase string
		objects  Objects
	}{
		{
			name:     "basic sprig functions - string manipulation",
			testCase: "sprig-basic",
			objects: Objects{
				objectKeyValues: value.Values{
					"name":    "hello",
					"message": "hello world",
					"numbers": []int{1, 2, 3},
					"text":    "hello",
				},
			},
		},
		{
			name:     "advanced sprig functions",
			testCase: "sprig-functions",
			objects: Objects{
				objectKeyValues: value.Values{
					"app": map[string]any{
						"name": "MyTestApp",
					},
					"env":     "production",
					"version": "1.0.0",
					"message": "hello world",
					"data":    "some data",
					"items":   []string{"apple", "banana", "cherry"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			tempDir := t.TempDir()

			// Build file paths
			inputFile := filepath.Join("testdata", tt.testCase, "input.yaml")
			expectedFile := filepath.Join("testdata", tt.testCase, "expected.yaml")
			dstFile := filepath.Join(tempDir, "output.yaml")

			// Apply template using testdata file
			err := ApplyToFile(ctx, inputFile, dstFile, tt.objects)
			require.NoError(t, err)

			// Read expected output
			expectedContent, err := os.ReadFile(expectedFile)
			require.NoError(t, err)

			// Read actual output and compare
			result, err := os.ReadFile(dstFile)
			require.NoError(t, err)

			// For the advanced sprig functions test, we'll need to handle non-deterministic functions
			if tt.testCase == "sprig-functions" {
				// Just verify that the file was processed without error and contains expected structure
				// We can't do exact comparison due to random/time functions
				require.Contains(t, string(result), "my-test-app")         // kebabcase of MyTestApp
				require.Contains(t, string(result), "PRODUCTION")          // upper of production
				require.Contains(t, string(result), "Hello World")         // title of hello world
				require.Contains(t, string(result), "apple,banana,cherry") // join
				require.Contains(t, string(result), "1.0.0")               // default uses actual value
			} else {
				require.Equal(t, string(expectedContent), string(result))
			}
		})
	}
}

func TestToYAML(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test", "value": 123},
			expected: "name: test\nvalue: 123",
		},
		{
			name:     "nested map",
			input:    map[string]any{"app": map[string]any{"name": "test", "port": 8080}},
			expected: "app:\n  name: test\n  port: 8080",
		},
		{
			name:     "array",
			input:    []string{"one", "two", "three"},
			expected: "- one\n- two\n- three",
		},
		{
			name:     "string",
			input:    "hello world",
			expected: "hello world",
		},
		{
			name:     "number",
			input:    42,
			expected: "42",
		},
		{
			name:     "boolean",
			input:    true,
			expected: "true",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := toYAML(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestMustToYAML(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test", "value": 123},
			expected: "name: test\nvalue: 123",
		},
		{
			name:     "nested map",
			input:    map[string]any{"app": map[string]any{"name": "test"}},
			expected: "app:\n  name: test",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mustToYAML(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestToYAMLPretty(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test", "value": 123},
			expected: "name: test\nvalue: 123",
		},
		{
			name: "nested map",
			input: map[string]any{
				"app": map[string]any{
					"name": "test",
					"config": map[string]any{
						"port":    8080,
						"enabled": true,
					},
				},
			},
			expected: "app:\n  name: test\n  config:\n    port: 8080\n    enabled: true",
		},
		{
			name:     "array",
			input:    []string{"one", "two", "three"},
			expected: "- one\n- two\n- three",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := toYAMLPretty(tt.input)
			// Use YAMLEq to compare YAML semantically (ignores key order)
			require.YAMLEq(t, tt.expected, result)
		})
	}
}

func TestFromYAML(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected map[string]interface{}
	}{
		{
			name:     "simple map",
			input:    "name: test\nvalue: 123",
			expected: map[string]interface{}{"name": "test", "value": uint64(123)},
		},
		{
			name:  "nested map",
			input: "app:\n  name: test\n  port: 8080",
			expected: map[string]interface{}{
				"app": map[string]interface{}{"name": "test", "port": uint64(8080)},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromYAML(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromYAML_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "invalid yaml syntax",
			input: "invalid: yaml: with: bad: indentation",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromYAML(tt.input)
			errMsg, ok := result["Error"]
			require.True(t, ok, "expected Error key in result map")
			require.Contains(t, errMsg, "yaml:")
		})
	}
}

func TestFromYAMLArray(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []interface{}
	}{
		{
			name:     "simple array",
			input:    "- one\n- two\n- three",
			expected: []interface{}{"one", "two", "three"},
		},
		{
			name:     "number array",
			input:    "- 1\n- 2\n- 3",
			expected: []interface{}{uint64(1), uint64(2), uint64(3)},
		},
		{
			name:     "mixed array",
			input:    "- 1\n- two\n- true",
			expected: []interface{}{uint64(1), "two", true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromYAMLArray(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromYAMLArray_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "not an array",
			input: "invalid: not an array",
		},
		{
			name:  "object instead of array",
			input: "key: value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromYAMLArray(tt.input)
			require.Len(t, result, 1, "expected single error message in array")
			errMsg, ok := result[0].(string)
			require.True(t, ok, "expected error message to be a string")
			require.NotEmpty(t, errMsg, "expected non-empty error message")
		})
	}
}

func TestToJSON(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test", "value": 123},
			expected: `{"name":"test","value":123}`,
		},
		{
			name:     "nested map",
			input:    map[string]any{"app": map[string]any{"name": "test"}},
			expected: `{"app":{"name":"test"}}`,
		},
		{
			name:     "array",
			input:    []string{"one", "two", "three"},
			expected: `["one","two","three"]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := toJSON(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestMustToJSON(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test"},
			expected: `{"name":"test"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := mustToJSON(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromJSON(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected map[string]interface{}
	}{
		{
			name:     "simple object",
			input:    `{"name":"test","value":123}`,
			expected: map[string]interface{}{"name": "test", "value": float64(123)},
		},
		{
			name:  "nested object",
			input: `{"app":{"name":"test"}}`,
			expected: map[string]interface{}{
				"app": map[string]interface{}{"name": "test"},
			},
		},
		{
			name:     "object with array",
			input:    `{"items":["a","b","c"]}`,
			expected: map[string]interface{}{"items": []interface{}{"a", "b", "c"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromJSON(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromJSON_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "invalid json syntax",
			input: `{invalid json}`,
		},
		{
			name:  "unclosed brace",
			input: `{"key":"value"`,
		},
		{
			name:  "trailing comma",
			input: `{"key":"value",}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromJSON(tt.input)
			errMsg, ok := result["Error"]
			require.True(t, ok, "expected Error key in result map")
			require.NotEmpty(t, errMsg)
		})
	}
}

func TestFromJSONArray(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []interface{}
	}{
		{
			name:     "simple array",
			input:    `["one","two","three"]`,
			expected: []interface{}{"one", "two", "three"},
		},
		{
			name:     "number array",
			input:    `[1,2,3]`,
			expected: []interface{}{float64(1), float64(2), float64(3)},
		},
		{
			name:     "mixed type array",
			input:    `[1,"two",true,null]`,
			expected: []interface{}{float64(1), "two", true, nil},
		},
		{
			name:     "nested arrays",
			input:    `[[1,2],[3,4]]`,
			expected: []interface{}{[]interface{}{float64(1), float64(2)}, []interface{}{float64(3), float64(4)}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromJSONArray(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromJSONArray_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "object instead of array",
			input: `{not an array}`,
		},
		{
			name:  "unclosed bracket",
			input: `["one","two"`,
		},
		{
			name:  "invalid json",
			input: `[1,2,]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromJSONArray(tt.input)
			require.Len(t, result, 1, "expected single error message in array")
			errMsg, ok := result[0].(string)
			require.True(t, ok, "expected error message to be a string")
			require.NotEmpty(t, errMsg)
		})
	}
}

func TestToTOML(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{
			name:     "simple map",
			input:    map[string]any{"name": "test", "value": 123},
			expected: "name = \"test\"\nvalue = 123\n",
		},
		{
			name: "nested map",
			input: map[string]any{
				"database": map[string]any{
					"host": "localhost",
					"port": 5432,
				},
			},
			expected: "[database]\n  host = \"localhost\"\n  port = 5432\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := toTOML(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromTOML(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected map[string]interface{}
	}{
		{
			name:     "simple map",
			input:    "name = \"test\"\nvalue = 123",
			expected: map[string]interface{}{"name": "test", "value": int64(123)},
		},
		{
			name:  "nested map",
			input: "[database]\nhost = \"localhost\"\nport = 5432",
			expected: map[string]interface{}{
				"database": map[string]interface{}{
					"host": "localhost",
					"port": int64(5432),
				},
			},
		},
		{
			name:  "array in toml",
			input: "items = [\"a\", \"b\", \"c\"]",
			expected: map[string]interface{}{
				"items": []interface{}{"a", "b", "c"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromTOML(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestFromTOML_Errors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "invalid toml syntax",
			input: "invalid toml content",
		},
		{
			name:  "missing equals",
			input: "key value",
		},
		{
			name:  "unclosed quote",
			input: "name = \"test",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := fromTOML(tt.input)
			errMsg, ok := result["Error"]
			require.True(t, ok, "expected Error key in result map")
			require.Contains(t, errMsg, "toml:")
		})
	}
}

func testState() *state.State {
	return &state.State{
		IPFamily: state.IPFamilyIPv4,
		RegistryInfo: state.RegistryInfo{
			Address:      "registry.example.com",
			Port:         5000,
			PushUsername: "push-user",
			PushPassword: "push-secret",
			PullUsername: "pull-user",
			PullPassword: "pull-secret",
			Secret:       "registry-secret",
			RegistryMode: state.RegistryModeNodePort,
		},
		GitServer: state.GitServerInfo{
			Address:      "git.example.com",
			PushUsername: "git-push-user",
			PushPassword: "git-push-secret",
			PullUsername: "git-pull-user",
			PullPassword: "git-pull-secret",
		},
		InjectorInfo: state.InjectorInfo{
			Image:                  "injector:latest",
			Port:                   5001,
			PayLoadConfigMapAmount: 3,
			PayLoadShaSum:          "abc123",
		},
		AgentInfo: state.AgentInfo{
			TLS: pki.GeneratedPKI{
				CA:   []byte("ca-data"),
				Cert: []byte("cert-data"),
				Key:  []byte("key-data"),
			},
		},
	}
}

func TestWithState_NilState(t *testing.T) {
	t.Parallel()
	objs := NewObjects(value.Values{})
	result, err := objs.WithState(StateAccess{})
	require.NoError(t, err)
	require.NotContains(t, result, objectKeyState)
}

func TestWithState_NonSensitiveFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{State: s})
	require.NoError(t, err)
	require.Contains(t, objs, objectKeyState)

	for tmpl, expected := range map[string]string{
		`{{ .State.StorageClass }}`:               "",
		`{{ .State.IPFamily }}`:                   string(s.IPFamily),
		`{{ .State.Registry.Address }}`:           s.RegistryInfo.Address,
		`{{ .State.Registry.PushUsername }}`:      s.RegistryInfo.PushUsername,
		`{{ .State.Registry.PullUsername }}`:      s.RegistryInfo.PullUsername,
		`{{ .State.Git.Address }}`:                s.GitServer.Address,
		`{{ .State.Git.PushUsername }}`:           s.GitServer.PushUsername,
		`{{ .State.Git.PullUsername }}`:           s.GitServer.PullUsername,
		`{{ .State.Injector.Image }}`:             s.InjectorInfo.Image,
		`{{ .State.Injector.PayloadConfigMaps }}`: "3",
		`{{ .State.Injector.PayloadShaSum }}`:     s.InjectorInfo.PayLoadShaSum,
	} {
		out, err := Apply(ctx, tmpl, objs)
		require.NoError(t, err, "template %q should render without error", tmpl)
		require.Equal(t, expected, out, "template %q rendered unexpected value", tmpl)
	}
}

func TestWithState_SensitiveFieldsBlockedWithoutOptIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{State: s})
	require.NoError(t, err)

	// Sensitive fields must not be accessible without declaring the group
	for _, tmpl := range []string{
		`{{ .State.Registry.PushPassword }}`,
		`{{ .State.Registry.PullPassword }}`,
		`{{ .State.Registry.Secret }}`,
		`{{ .State.Registry.Htpasswd }}`,
		`{{ .State.Git.PushPassword }}`,
		`{{ .State.Git.PullPassword }}`,
		`{{ .State.Agent.CA }}`,
		`{{ .State.Agent.Cert }}`,
		`{{ .State.Agent.Key }}`,
	} {
		_, err := Apply(ctx, tmpl, objs)
		require.Error(t, err, "template %q should fail without the matching stateAccess group", tmpl)
	}
}

func TestWithState_RegistryCredentialsGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{
		State:      s,
		AccessKeys: []api.StateAccessKey{api.StateAccessRegistryCredentials},
	})
	require.NoError(t, err)

	for tmpl, expected := range map[string]string{
		`{{ .State.Registry.PushPassword }}`: s.RegistryInfo.PushPassword,
		`{{ .State.Registry.PullPassword }}`: s.RegistryInfo.PullPassword,
		`{{ .State.Registry.Secret }}`:       s.RegistryInfo.Secret,
	} {
		out, err := Apply(ctx, tmpl, objs)
		require.NoError(t, err, "template %q should render with registryCredentials", tmpl)
		require.Equal(t, expected, out)
	}
	// Other sensitive groups must still be blocked
	_, err = Apply(ctx, `{{ .State.Git.PushPassword }}`, objs)
	require.Error(t, err, "gitCredentials should still be blocked")
}

func TestWithState_GitCredentialsGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{
		State:      s,
		AccessKeys: []api.StateAccessKey{api.StateAccessGitCredentials},
	})
	require.NoError(t, err)

	for tmpl, expected := range map[string]string{
		`{{ .State.Git.PushPassword }}`: s.GitServer.PushPassword,
		`{{ .State.Git.PullPassword }}`: s.GitServer.PullPassword,
	} {
		out, err := Apply(ctx, tmpl, objs)
		require.NoError(t, err, "template %q should render with gitCredentials", tmpl)
		require.Equal(t, expected, out)
	}
	// Other groups must remain blocked
	_, err = Apply(ctx, `{{ .State.Registry.PushPassword }}`, objs)
	require.Error(t, err, "registryCredentials should still be blocked")
}

func TestWithState_AgentCertsGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{
		State:      s,
		AccessKeys: []api.StateAccessKey{api.StateAccessAgentCerts},
	})
	require.NoError(t, err)

	for tmpl, expectedB64 := range map[string][]byte{
		`{{ .State.Agent.CA }}`:   s.AgentInfo.TLS.CA,
		`{{ .State.Agent.Cert }}`: s.AgentInfo.TLS.Cert,
		`{{ .State.Agent.Key }}`:  s.AgentInfo.TLS.Key,
	} {
		out, err := Apply(ctx, tmpl, objs)
		require.NoError(t, err, "template %q should render with agentCerts", tmpl)
		require.Equal(t, base64.StdEncoding.EncodeToString(expectedB64), out)
	}

	// Other groups must remain blocked
	_, err = Apply(ctx, `{{ .State.Registry.PushPassword }}`, objs)
	require.Error(t, err, "registryCredentials should still be blocked")
	_, err = Apply(ctx, `{{ .State.Git.PushPassword }}`, objs)
	require.Error(t, err, "gitCredentials should still be blocked")
}

func TestWithState_AgentMutationPolicy(t *testing.T) {
	t.Parallel()
	for _, policy := range []state.MutationPolicy{state.MutationPolicyAll, state.MutationPolicyLabeled} {
		t.Run(string(policy), func(t *testing.T) {
			t.Parallel()
			for _, keys := range [][]api.StateAccessKey{nil, {api.StateAccessAgentCerts}} {
				s := testState()
				s.AgentInfo.MutationPolicy = policy
				objs, err := NewObjects(value.Values{}).WithState(StateAccess{State: s, AccessKeys: keys})
				require.NoError(t, err)
				out, err := Apply(t.Context(), `{{ .State.Agent.MutationPolicy }}`, objs)
				require.NoError(t, err)
				require.Equal(t, string(policy), out)
			}
		})
	}
}

func TestWithState_MultipleGroups(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := testState()
	objs, err := NewObjects(value.Values{}).WithState(StateAccess{
		State: s,
		AccessKeys: []api.StateAccessKey{
			api.StateAccessRegistryCredentials,
			api.StateAccessGitCredentials,
		},
	})
	require.NoError(t, err)

	// Both declared groups are accessible
	for tmpl, expected := range map[string]string{
		`{{ .State.Registry.PushPassword }}`: s.RegistryInfo.PushPassword,
		`{{ .State.Registry.PullPassword }}`: s.RegistryInfo.PullPassword,
		`{{ .State.Git.PushPassword }}`:      s.GitServer.PushPassword,
		`{{ .State.Git.PullPassword }}`:      s.GitServer.PullPassword,
	} {
		out, err := Apply(ctx, tmpl, objs)
		require.NoError(t, err, "template %q should render", tmpl)
		require.Equal(t, expected, out)
	}

	// Undeclared groups remain blocked
	_, err = Apply(ctx, `{{ .State.Agent.CA }}`, objs)
	require.Error(t, err, "agentCerts should still be blocked")
}
