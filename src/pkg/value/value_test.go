// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package value supports values files and validation
package value

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/test/testutil"
)

func TestParseLocalFile_ErrorOmitsValues(t *testing.T) {
	t.Parallel()
	for name, contents := range map[string]string{
		"source excerpt": "registry:\n  password: credential-canary\nbroken\n",
		"tagged scalar":  "password: !!bool credential-canary\n",
		"directive":      "%YAML credential-canary\n---\npassword: secret\n",
		"alias":          "password: *credential-canary\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "rendered-values.yaml")
			require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
			_, err := ParseLocalFile(t.Context(), path)
			require.ErrorContains(t, err, "failed to decode YAML from values file "+path+": [")
			require.ErrorContains(t, err, "] could not load values file")
			require.NotContains(t, err.Error(), "credential-canary")
		})
	}
}

func TestParseFiles(t *testing.T) {
	tests := []struct {
		name           string
		files          []string
		expectedResult Values
	}{
		{
			name:           "empty file list",
			files:          []string{},
			expectedResult: Values{},
		},
		{
			name:  "single valid YAML file",
			files: []string{"testdata/valid/simple.yaml"},
			expectedResult: Values{
				"my-component": map[string]any{
					"key1": "value1",
					"key2": "value2",
				},
			},
		},
		{
			name: "multiple YAML files merge",
			files: []string{
				"testdata/valid/merge1.yaml",
				"testdata/valid/merge2.yaml",
			},
			expectedResult: Values{
				"app": map[string]any{
					"name":     "myapp",
					"version":  "1.0",
					"replicas": uint64(3),
				},
				"config": map[string]any{
					"debug": true,
				},
			},
		},
		{
			name: "multiple YAML files can merge with later files overwriting previous ones",
			files: []string{
				"testdata/valid/merge1.yaml",
				"testdata/valid/merge2.yaml",
				"testdata/valid/merge-overwrite.yaml",
			},
			expectedResult: Values{
				"app": map[string]any{
					"name":     "myapp",
					"version":  "1.0",
					"replicas": uint64(4),
				},
				"config": map[string]any{
					"debug": true,
				},
			},
		},
		{
			name: "multiple YAML files can merge with later files overwriting previous ones (flipped order)",
			files: []string{
				"testdata/valid/merge-overwrite.yaml",
				"testdata/valid/merge2.yaml",
			},
			expectedResult: Values{
				"app": map[string]any{
					"replicas": uint64(3),
				},
				"config": map[string]any{
					"debug": true,
				},
			},
		},
		{
			name:  "complex nested YAML",
			files: []string{"testdata/valid/complex.yaml"},
			expectedResult: Values{
				"deployment": map[string]any{
					"replicas": uint64(3),
					"image": map[string]any{
						"repository": "nginx",
						"tag":        "1.21",
					},
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu":    "100m",
							"memory": "128Mi",
						},
						"requests": map[string]any{
							"cpu":    "50m",
							"memory": "64Mi",
						},
					},
				},
				"service": map[string]any{
					"type":       "ClusterIP",
					"port":       uint64(80),
					"targetPort": uint64(8080),
				},
				"ingress": map[string]any{
					"enabled": true,
					"annotations": map[string]any{
						"kubernetes.io/ingress.class": "nginx",
					},
					"hosts": []any{
						map[string]any{
							"host": "example.com",
							"paths": []any{
								map[string]any{
									"path":     "/",
									"pathType": "Prefix",
								},
							},
						},
					},
				},
			},
		},
		{
			name:           "empty YAML file",
			files:          []string{"testdata/valid/empty.yaml"},
			expectedResult: Values{},
		},
		{
			name:  "YAML with null values",
			files: []string{"testdata/valid/nulls.yaml"},
			expectedResult: Values{
				"key1": nil,
				"key2": nil,
				"key3": "",
			},
		},
		{
			name:  "YAML with arrays and mixed types",
			files: []string{"testdata/valid/arrays.yaml"},
			expectedResult: Values{
				"items": []any{
					map[string]any{"name": "item1", "count": uint64(5), "enabled": true},
					map[string]any{"name": "item2", "count": uint64(10), "enabled": false},
				},
				"numbers": []any{
					uint64(1),
					uint64(2),
					uint64(3),
					uint64(4),
					uint64(5),
				},
				"mixed": map[string]any{
					"string":  "hello",
					"number":  uint64(42),
					"boolean": true,
					"float":   3.14,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)

			result, err := ParseFiles(ctx, tt.files, ParseFilesOptions{})
			require.NoError(t, err)
			require.Equal(t, tt.expectedResult, result)
		})
	}
}

func TestParseFiles_Errors(t *testing.T) {
	tests := []struct {
		name  string
		files []string
	}{
		{
			name:  "non-existent file",
			files: []string{"testdata/nonexistent.yaml"},
		},
		{
			name: "both existing and non-existing files",
			files: []string{
				"testdata/valid/simple.yaml",
				"testdata/nonexistent.yaml",
			},
		},
		{
			name:  "invalid YAML syntax",
			files: []string{"testdata/invalid/malformed.yaml"},
		},
		{
			name:  "malformed YAML with tabs",
			files: []string{"testdata/invalid/tabs.yaml"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)

			result, err := ParseFiles(ctx, tt.files, ParseFilesOptions{})
			require.Error(t, err)
			require.Nil(t, result)
		})
	}
}

func TestParseLocalFile(t *testing.T) {
	tests := []struct {
		name           string
		file           string
		expectedResult Values
		expectError    bool
	}{
		{
			name: "single valid YAML file",
			file: "testdata/valid/simple.yaml",
			expectedResult: Values{
				"my-component": map[string]any{
					"key1": "value1",
					"key2": "value2",
				},
			},
			expectError: false,
		},
		{
			name: "complex nested YAML",
			file: "testdata/valid/complex.yaml",
			expectedResult: Values{
				"deployment": map[string]any{
					"replicas": uint64(3),
					"image": map[string]any{
						"repository": "nginx",
						"tag":        "1.21",
					},
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu":    "100m",
							"memory": "128Mi",
						},
						"requests": map[string]any{
							"cpu":    "50m",
							"memory": "64Mi",
						},
					},
				},
				"service": map[string]any{
					"type":       "ClusterIP",
					"port":       uint64(80),
					"targetPort": uint64(8080),
				},
				"ingress": map[string]any{
					"enabled": true,
					"annotations": map[string]any{
						"kubernetes.io/ingress.class": "nginx",
					},
					"hosts": []any{
						map[string]any{
							"host": "example.com",
							"paths": []any{
								map[string]any{
									"path":     "/",
									"pathType": "Prefix",
								},
							},
						},
					},
				},
			},
			expectError: false,
		},
		{
			name:           "empty YAML file",
			file:           "testdata/valid/empty.yaml",
			expectedResult: Values{},
			expectError:    false,
		},
		{
			name:           "file does not exist",
			file:           "testdata/nonexistent.yaml",
			expectedResult: Values{},
			expectError:    false,
		},
		{
			name:           "invalid YAML syntax",
			file:           "testdata/invalid/malformed.yaml",
			expectedResult: Values{},
			expectError:    true,
		},
		{
			name:           "malformed YAML with tabs",
			file:           "testdata/invalid/tabs.yaml",
			expectedResult: Values{},
			expectError:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)

			result, err := ParseLocalFile(ctx, tt.file)

			if tt.expectError {
				require.Error(t, err)
				require.Equal(t, tt.expectedResult, result)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.expectedResult, result)
			}
		})
	}
}

func TestExtract(t *testing.T) {
	tests := []struct {
		name   string
		values Values
		path   Path
		expect any
	}{
		{
			name: "extract root path returns entire map (as a `map` not a `Values`)",
			values: Values{
				"key1": "value1",
				"key2": map[string]any{
					"nested": "value2",
				},
			},
			path: ".",
			expect: map[string]any{
				"key1": "value1",
				"key2": map[string]any{
					"nested": "value2",
				},
			},
		},
		{
			name: "extract simple key",
			values: Values{
				"key1": "value1",
				"key2": "value2",
			},
			path:   ".key1",
			expect: "value1",
		},
		{
			name: "extract nested key",
			values: Values{
				"app": map[string]any{
					"name":    "myapp",
					"version": "1.0",
				},
			},
			path:   ".app.name",
			expect: "myapp",
		},
		{
			name: "extract deeply nested key",
			values: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu": "100m",
						},
					},
				},
			},
			path:   ".deployment.resources.limits.cpu",
			expect: "100m",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := tt.values.Extract(tt.path)
			require.NoError(t, err)
			require.Equal(t, tt.expect, result)
		})
	}
}

func TestExtract_Errors(t *testing.T) {
	tests := []struct {
		name      string
		values    Values
		path      Path
		errSubstr string
	}{
		{
			name: "error on non-existent key",
			values: Values{
				"key1": "value1",
			},
			path:      ".key2",
			errSubstr: "not found",
		},
		{
			name: "error on non-existent nested key",
			values: Values{
				"app": map[string]any{
					"name": "myapp",
				},
			},
			path:      ".app.version",
			errSubstr: "not found",
		},
		{
			name: "error on traversing non-map",
			values: Values{
				"app": "string-value",
			},
			path:      ".app.name",
			errSubstr: "expected map",
		},
		{
			name:      "error on invalid path format (no leading dot)",
			values:    Values{},
			path:      "key",
			errSubstr: "invalid path format",
		},
		{
			name:      "error on empty path",
			values:    Values{},
			path:      "",
			errSubstr: "invalid path format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := tt.values.Extract(tt.path)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errSubstr)
			require.Nil(t, result)
		})
	}
}

func TestSet(t *testing.T) {
	tests := []struct {
		name   string
		values Values
		path   Path
		value  any
		expect Values
	}{
		{
			name:   "set at root path merges map contents",
			values: Values{"existing": "value"},
			path:   ".",
			value:  map[string]any{"new": "data", "another": 123},
			expect: Values{"existing": "value", "new": "data", "another": 123},
		},
		{
			name:   "set at root overwrites existing keys",
			values: Values{"key": "old"},
			path:   ".",
			value:  map[string]any{"key": "new"},
			expect: Values{"key": "new"},
		},
		{
			name:   "set simple key",
			values: Values{},
			path:   ".key1",
			value:  "value1",
			expect: Values{"key1": "value1"},
		},
		{
			name:   "set overwrites existing key",
			values: Values{"key1": "old"},
			path:   ".key1",
			value:  "new",
			expect: Values{"key1": "new"},
		},
		{
			name:   "set nested key creates intermediate maps",
			values: Values{},
			path:   ".app.name",
			value:  "myapp",
			expect: Values{"app": map[string]any{"name": "myapp"}},
		},
		{
			name:   "set nested key in existing map",
			values: Values{"app": map[string]any{"version": "1.0"}},
			path:   ".app.name",
			value:  "myapp",
			expect: Values{"app": map[string]any{"version": "1.0", "name": "myapp"}},
		},
		{
			name:   "set deeply nested key",
			values: Values{},
			path:   ".deployment.resources.limits.cpu",
			value:  "100m",
			expect: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu": "100m",
						},
					},
				},
			},
		},
		{
			name: "merge map value into a deeply nested map",
			values: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"memory": "512Mi",
						},
					},
				},
			},
			path: ".deployment.resources.limits",
			value: map[string]any{
				"cpu": "100m",
			},
			expect: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu":    "100m",
							"memory": "512Mi",
						},
					},
				},
			},
		},
		{
			name: "merge map value into a root path",
			values: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"memory": "512Mi",
						},
					},
				},
			},
			path: ".",
			value: map[string]any{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu": "100m",
						},
					},
				},
			},
			expect: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu":    "100m",
							"memory": "512Mi",
						},
					},
				},
			},
		},
		{
			name:   "set with various value types",
			values: Values{},
			path:   ".config",
			value:  map[string]any{"enabled": true, "count": 42, "rate": 3.14},
			expect: Values{
				"config": map[string]any{"enabled": true, "count": 42, "rate": 3.14},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.values.Set(tt.path, tt.value)
			require.NoError(t, err)
			require.Equal(t, tt.expect, tt.values)
		})
	}
}

func TestSet_Errors(t *testing.T) {
	tests := []struct {
		name      string
		values    Values
		path      Path
		value     any
		errSubstr string
	}{
		{
			name:      "error on non-map value at root",
			values:    Values{},
			path:      ".",
			value:     "string value",
			errSubstr: "cannot merge non-map value at root path",
		},
		{
			name:      "error on conflict with non-map",
			values:    Values{"app": "string-value"},
			path:      ".app.name",
			value:     "myapp",
			errSubstr: "conflict",
		},
		{
			name:      "error on invalid path format (no leading dot)",
			values:    Values{},
			path:      "key",
			value:     "value",
			errSubstr: "invalid path format",
		},
		{
			name:      "error on empty path",
			values:    Values{},
			path:      "",
			value:     "value",
			errSubstr: "invalid path format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.values.Set(tt.path, tt.value)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errSubstr)
		})
	}
}

func TestDeepMerge(t *testing.T) {
	tests := []struct {
		name    string
		dst     Values
		sources []Values
		expect  Values
	}{
		{
			name:    "merge single map",
			dst:     Values{"key1": "value1"},
			sources: []Values{{"key2": "value2"}},
			expect:  Values{"key1": "value1", "key2": "value2"},
		},
		{
			name: "merge multiple maps",
			dst:  Values{"key1": "value1"},
			sources: []Values{
				{"key2": "value2"},
				{"key3": "value3"},
			},
			expect: Values{"key1": "value1", "key2": "value2", "key3": "value3"},
		},
		{
			name: "later sources override earlier ones",
			dst:  Values{"key": "original"},
			sources: []Values{
				{"key": "first"},
				{"key": "second"},
			},
			expect: Values{"key": "second"},
		},
		{
			name: "nested maps merge recursively",
			dst: Values{
				"app": map[string]any{
					"name": "myapp",
				},
			},
			sources: []Values{
				{
					"app": map[string]any{
						"version": "1.0",
					},
				},
			},
			expect: Values{
				"app": map[string]any{
					"name":    "myapp",
					"version": "1.0",
				},
			},
		},
		{
			name: "deeply nested maps merge",
			dst: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu": "100m",
						},
					},
				},
			},
			sources: []Values{
				{
					"deployment": map[string]any{
						"resources": map[string]any{
							"limits": map[string]any{
								"memory": "128Mi",
							},
						},
					},
				},
			},
			expect: Values{
				"deployment": map[string]any{
					"resources": map[string]any{
						"limits": map[string]any{
							"cpu":    "100m",
							"memory": "128Mi",
						},
					},
				},
			},
		},
		{
			name: "non-map values overwrite",
			dst: Values{
				"key": map[string]any{
					"nested": "value",
				},
			},
			sources: []Values{
				{"key": "string-value"},
			},
			expect: Values{"key": "string-value"},
		},
		{
			name:    "nil source is skipped",
			dst:     Values{"key1": "value1"},
			sources: []Values{nil, {"key2": "value2"}},
			expect:  Values{"key1": "value1", "key2": "value2"},
		},
		{
			name:    "empty sources list",
			dst:     Values{"key": "value"},
			sources: []Values{},
			expect:  Values{"key": "value"},
		},
		{
			name: "complex merge with precedence",
			dst:  Values{"replicas": 1},
			sources: []Values{
				{
					"replicas": 2,
					"image": map[string]any{
						"tag": "v1.0",
					},
				},
				{
					"replicas": 3,
					"service": map[string]any{
						"type": "LoadBalancer",
					},
				},
			},
			expect: Values{
				"replicas": 3,
				"image": map[string]any{
					"tag": "v1.0",
				},
				"service": map[string]any{
					"type": "LoadBalancer",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.dst.DeepMerge(tt.sources...)
			require.Equal(t, tt.expect, tt.dst)
		})
	}
}

// A merge must not hand the destination a live reference into the
// source, or a later write through the destination silently rewrites the source tree.
func TestDeepMergeDoesNotShareNestedValuesWithSource(t *testing.T) {
	t.Parallel()
	src := Values{
		"nested": map[string]any{
			"keep": "original",
			"list": []any{map[string]any{"deep": "original"}},
		},
	}
	snapshot := Values{
		"nested": map[string]any{
			"keep": "original",
			"list": []any{map[string]any{"deep": "original"}},
		},
	}

	dst := Values{}
	dst.DeepMerge(src)
	require.Equal(t, snapshot, dst)

	// Writing through the destination must leave the source alone.
	dst.DeepMerge(Values{"nested": map[string]any{"keep": "mutated"}})
	nested, ok := dst["nested"].(map[string]any)
	require.True(t, ok)
	list, ok := nested["list"].([]any)
	require.True(t, ok)
	deepMap, ok := list[0].(map[string]any)
	require.True(t, ok)
	deepMap["deep"] = "mutated"

	require.Equal(t, snapshot, src)
}

func TestSetDoesNotShareNestedValuesWithNewVal(t *testing.T) {
	t.Parallel()
	newVal := map[string]any{"keep": "original"}
	snapshot := map[string]any{"keep": "original"}

	dst := Values{}
	require.NoError(t, dst.Set(".target", newVal))
	require.Equal(t, snapshot, dst["target"])

	require.NoError(t, dst.Set(".target.keep", "mutated"))
	require.Equal(t, snapshot, newVal)
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name       string
		valuesFile string
		schemaFile string
		opts       ValidateOptions
	}{
		{
			name:       "valid values pass schema validation",
			valuesFile: "testdata/schema/valid-values.yaml",
			schemaFile: "testdata/schema/simple.schema.json",
			opts:       ValidateOptions{},
		},
		{
			name:       "missing required field passes when SkipRequired is true",
			valuesFile: "testdata/schema/invalid-values.yaml",
			schemaFile: "testdata/schema/simple.schema.json",
			opts:       ValidateOptions{SkipRequired: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)

			vals, err := ParseFiles(ctx, []string{tt.valuesFile}, ParseFilesOptions{})
			require.NoError(t, err)

			err = vals.Validate(ctx, tt.schemaFile, tt.opts)
			require.NoError(t, err)
		})
	}
}

func TestValidate_Errors(t *testing.T) {
	tests := []struct {
		name        string
		valuesFile  string
		schemaFile  string
		opts        ValidateOptions
		errContains string
	}{
		{
			name:        "missing required field",
			valuesFile:  "testdata/schema/invalid-values.yaml",
			schemaFile:  "testdata/schema/simple.schema.json",
			opts:        ValidateOptions{},
			errContains: "schema validation failed",
		},
		{
			name:        "nonexistent schema file",
			valuesFile:  "testdata/schema/valid-values.yaml",
			schemaFile:  "testdata/schema/nonexistent.schema.json",
			opts:        ValidateOptions{},
			errContains: "failed to load or parse schema",
		},
		{
			name:        "non-required errors still caught when SkipRequired is true",
			valuesFile:  "testdata/schema/invalid-range.yaml",
			schemaFile:  "testdata/schema/simple.schema.json",
			opts:        ValidateOptions{SkipRequired: true},
			errContains: "schema validation failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.TestContext(t)

			vals, err := ParseFiles(ctx, []string{tt.valuesFile}, ParseFilesOptions{})
			require.NoError(t, err)

			err = vals.Validate(ctx, tt.schemaFile, tt.opts)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errContains)
		})
	}
}

func TestDelete(t *testing.T) {
	tests := []struct {
		name   string
		values Values
		path   Path
		expect Values
	}{
		{
			name:   "delete simple key",
			values: Values{"key1": "value1", "key2": "value2"},
			path:   ".key1",
			expect: Values{"key2": "value2"},
		},
		{
			name:   "delete nested key",
			values: Values{"app": map[string]any{"name": "myapp", "version": "1.0"}},
			path:   ".app.version",
			expect: Values{"app": map[string]any{"name": "myapp"}},
		},
		{
			name:   "delete missing key is a no-op",
			values: Values{"app": map[string]any{"name": "myapp"}},
			path:   ".app.version",
			expect: Values{"app": map[string]any{"name": "myapp"}},
		},
		{
			name:   "delete with missing intermediate key is a no-op",
			values: Values{"app": map[string]any{"name": "myapp"}},
			path:   ".missing.key",
			expect: Values{"app": map[string]any{"name": "myapp"}},
		},
		{
			name:   "delete deeply nested key",
			values: Values{"a": map[string]any{"b": map[string]any{"c": "v", "d": "keep"}}},
			path:   ".a.b.c",
			expect: Values{"a": map[string]any{"b": map[string]any{"d": "keep"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.values.Delete(tt.path)
			require.NoError(t, err)
			require.Equal(t, tt.expect, tt.values)
		})
	}
}

func TestDelete_Errors(t *testing.T) {
	tests := []struct {
		name      string
		values    Values
		path      Path
		errSubstr string
	}{
		{
			name:      "error on root path",
			values:    Values{"key": "value"},
			path:      ".",
			errSubstr: "cannot delete root path",
		},
		{
			name:      "error on invalid path format",
			values:    Values{},
			path:      "key",
			errSubstr: "invalid path format",
		},
		{
			name:      "error when intermediate key is not a map",
			values:    Values{"app": "string-value"},
			path:      ".app.name",
			errSubstr: "expected map",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.values.Delete(tt.path)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errSubstr)
		})
	}
}

func TestDeepCopy(t *testing.T) {
	t.Parallel()
	original := Values{
		"scalar": "value",
		"nested": map[string]any{
			"key":  "val",
			"list": []any{1, map[string]any{"deep": "x"}},
		},
	}
	snapshot := Values{
		"scalar": "value",
		"nested": map[string]any{
			"key":  "val",
			"list": []any{1, map[string]any{"deep": "x"}},
		},
	}

	cp := original.DeepCopy()
	require.Equal(t, snapshot, cp)

	// Mutate every level of the copy; the original must be untouched.
	require.NoError(t, cp.Delete(".nested.key"))
	nested, ok := cp["nested"].(map[string]any)
	require.True(t, ok)
	list, ok := nested["list"].([]any)
	require.True(t, ok)
	deepMap, ok := list[1].(map[string]any)
	require.True(t, ok)
	deepMap["deep"] = "mutated"

	require.Equal(t, snapshot, original)
}

func TestInferType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		in       string
		expected any
	}{
		{name: "true is a bool", in: "true", expected: true},
		{name: "false is a bool", in: "false", expected: false},
		{name: "mixed-case bool", in: "True", expected: true},
		{name: "null stays a string", in: "null", expected: "null"},
		{name: "whole number is int64", in: "3", expected: int64(3)},
		{name: "zero is int64", in: "0", expected: int64(0)},
		{name: "negative whole number is int64", in: "-5", expected: int64(-5)},
		{name: "decimal stays a string", in: "3.14", expected: "3.14"},
		{name: "leading zero stays a string", in: "0755", expected: "0755"},
		{name: "semver stays a string", in: "1.0.0", expected: "1.0.0"},
		{name: "plain word stays a string", in: "my-site", expected: "my-site"},
		{name: "empty stays a string", in: "", expected: ""},
		{name: "single quotes force a string bool", in: "'true'", expected: "true"},
		{name: "single quotes force a string int", in: "'123'", expected: "123"},
		{name: "single quotes preserve inner content", in: "''", expected: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, InferType(tt.in))
		})
	}
}
