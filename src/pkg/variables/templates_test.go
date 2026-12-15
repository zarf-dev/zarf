// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package variables

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/logger"
)

var start = `
This is a test file for templating.

  ###PREFIX_VAR_REPLACE_ME###
  ###PREFIX_CONST_REPLACE_ME###
  ###PREFIX_APP_REPLACE_ME###
  ###PREFIX_NON_EXIST###
`
var simple = `
This is a test file for templating.

  VAR_REPLACED
  CONST_REPLACED
  APP_REPLACED
  ###PREFIX_NON_EXIST###
`
var multiline = `
This is a test file for templating.

  VAR_REPLACED
VAR_SECOND
  CONST_REPLACED
CONST_SECOND
  APP_REPLACED
APP_SECOND
  ###PREFIX_NON_EXIST###
`
var autoIndent = `
This is a test file for templating.

  VAR_REPLACED
  VAR_SECOND
  CONST_REPLACED
  CONST_SECOND
  APP_REPLACED
  APP_SECOND
  ###PREFIX_NON_EXIST###
`
var file = `
This is a test file for templating.

  The contents of this file become the template value
  CONSTs Don't Support File
  The contents of this file become the template value
  ###PREFIX_NON_EXIST###
`

func TestReplaceTextTemplate(t *testing.T) {
	type test struct {
		vc           VariableConfig
		path         string
		wantErr      bool
		wantContents string
	}

	tests := []test{
		{
			vc: VariableConfig{
				applicationTemplates: map[string]*TextTemplate{
					"###PREFIX_APP_REPLACE_ME###": {Value: "APP_REPLACED"},
				},
			},
			path:         "non-existent.test",
			wantErr:      true,
			wantContents: start,
		},
		{
			wantContents: start,
			vc:           VariableConfig{},
		},
		{
			vc: VariableConfig{
				templatePrefix: "PREFIX",
				setVariableMap: SetVariableMap{
					"REPLACE_ME": {Value: "VAR_REPLACED"},
				},
				constants: []api.Constant{{Name: "REPLACE_ME", Value: "CONST_REPLACED"}},
				applicationTemplates: map[string]*TextTemplate{
					"###PREFIX_APP_REPLACE_ME###": {Value: "APP_REPLACED"},
				},
			},
			wantContents: simple,
		},
		{
			vc: VariableConfig{
				templatePrefix: "PREFIX",
				setVariableMap: SetVariableMap{
					"REPLACE_ME": {Value: "VAR_REPLACED\nVAR_SECOND"},
				},
				constants: []api.Constant{{Name: "REPLACE_ME", Value: "CONST_REPLACED\nCONST_SECOND"}},
				applicationTemplates: map[string]*TextTemplate{
					"###PREFIX_APP_REPLACE_ME###": {Value: "APP_REPLACED\nAPP_SECOND"},
				},
			},
			wantContents: multiline,
		},
		{
			vc: VariableConfig{
				templatePrefix: "PREFIX",
				setVariableMap: SetVariableMap{
					"REPLACE_ME": {Value: "VAR_REPLACED\nVAR_SECOND", Variable: api.Variable{AutoIndent: true}},
				},
				constants: []api.Constant{{Name: "REPLACE_ME", Value: "CONST_REPLACED\nCONST_SECOND", AutoIndent: true}},
				applicationTemplates: map[string]*TextTemplate{
					"###PREFIX_APP_REPLACE_ME###": {Value: "APP_REPLACED\nAPP_SECOND", AutoIndent: true},
				},
			},
			wantContents: autoIndent,
		},
		{
			vc: VariableConfig{
				templatePrefix: "PREFIX",
				setVariableMap: SetVariableMap{
					"REPLACE_ME": {Value: "testdata/file.txt", Variable: api.Variable{Type: api.FileVariableType}},
				},
				constants: []api.Constant{{Name: "REPLACE_ME", Value: "CONSTs Don't Support File"}},
				applicationTemplates: map[string]*TextTemplate{
					"###PREFIX_APP_REPLACE_ME###": {Value: "testdata/file.txt", Type: api.FileVariableType},
				},
			},
			wantContents: file,
		},
	}

	for _, tc := range tests {
		if tc.path == "" {
			func() {
				tmpDir := t.TempDir()
				tc.path = filepath.Join(tmpDir, "templates.test")

				f, err := os.Create(tc.path)
				require.NoError(t, err)

				defer func() {
					require.NoError(t, f.Close())
				}()

				_, err = f.WriteString(start)
				require.NoError(t, err)
			}()
		}

		gotErr := tc.vc.ReplaceTextTemplate(tc.path)
		if tc.wantErr {
			require.Error(t, gotErr)
		} else {
			require.NoError(t, gotErr)
			gotContents, err := os.ReadFile(tc.path)
			require.NoError(t, err)
			require.Equal(t, tc.wantContents, string(gotContents))
		}
	}
}

func TestReplaceTextTemplateHandlesLongLines(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "manifest.yaml")
	longLine := "data: " + strings.Repeat("a", 2*1024*1024)
	original := "name: ###PREFIX_VAR_NAME###\n" + longLine + "\ntrailing: value\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))

	vc := VariableConfig{
		templatePrefix:       "PREFIX",
		applicationTemplates: map[string]*TextTemplate{},
		setVariableMap: SetVariableMap{
			"NAME": {Value: "example"},
		},
	}
	require.NoError(t, vc.ReplaceTextTemplate(path))

	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "name: example\n"+longLine+"\ntrailing: value\n", string(contents))
}

func TestReplaceTextTemplatePreservesUnreadableFileVariable(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "manifest.yaml")
	original := "before ###PREFIX_VAR_CONFIG### after\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))

	vc := VariableConfig{
		templatePrefix:       "PREFIX",
		applicationTemplates: map[string]*TextTemplate{},
		setVariableMap: SetVariableMap{
			"CONFIG": {Value: filepath.Join(t.TempDir(), "missing.txt"), Variable: api.Variable{Type: api.FileVariableType}},
		},
		logger: logger.From(context.Background()),
	}
	require.NoError(t, vc.ReplaceTextTemplate(path))

	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, original, string(contents))
}
