// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package variables contains functions for interacting with variables
package variables

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/pkg/helpers"
)

// TextTemplate represents a value to be templated into a text file.
type TextTemplate struct {
	Sensitive  bool
	AutoIndent bool
	Type       api.VariableType
	Value      string
}

// GetAllTemplates gets all of the current templates stored in the VariableConfig
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
func (vc *VariableConfig) GetAllTemplates() map[string]*TextTemplate {
	templateMap := vc.applicationTemplates

	for key, variable := range vc.setVariableMap {
		// Variable keys are always uppercase in the format ###ZARF_VAR_KEY###
		templateMap[strings.ToUpper(fmt.Sprintf("###%s_VAR_%s###", vc.templatePrefix, key))] = &TextTemplate{
			Value:      variable.Value,
			Sensitive:  variable.Sensitive,
			AutoIndent: variable.AutoIndent,
			Type:       variable.Type,
		}
	}

	for _, constant := range vc.constants {
		// Constant keys are always uppercase in the format ###ZARF_CONST_KEY###
		templateMap[strings.ToUpper(fmt.Sprintf("###%s_CONST_%s###", vc.templatePrefix, constant.Name))] = &TextTemplate{
			Value:      constant.Value,
			AutoIndent: constant.AutoIndent,
		}
	}

	return templateMap
}

// ReplaceTextTemplate loads a file from a given path, replaces text in it and writes it back in place.
//
// Deprecated: Only supported by deprecated v1alpha1 packages.
func (vc *VariableConfig) ReplaceTextTemplate(path string) (err error) {
	templateMap := vc.GetAllTemplates()
	if len(templateMap) == 0 {
		return nil
	}
	templateRegex := fmt.Sprintf("###%s_[A-Z0-9_]+###", strings.ToUpper(vc.templatePrefix))

	textFile, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		err2 := textFile.Close()
		err = errors.Join(err, err2)
	}()
	// This regex takes a line and parses the text before and after a discovered template: https://regex101.com/r/ilUxAz/1
	regexTemplateLine := regexp.MustCompile(fmt.Sprintf("(?P<preTemplate>.*?)(?P<template>%s)(?P<postTemplate>.*)", templateRegex))

	fileReader := bufio.NewReader(textFile)

	var text strings.Builder
	for {
		rawLine, readErr := fileReader.ReadString('\n')
		if len(rawLine) > 0 {
			line := strings.TrimSuffix(rawLine, "\n")
			line = strings.TrimSuffix(line, "\r")

			var lineBuilder strings.Builder
			for {
				matches := regexTemplateLine.FindStringSubmatch(line)

				// No template left on this line so move on
				if len(matches) == 0 {
					lineBuilder.WriteString(line)
					break
				}

				preTemplate := matches[regexTemplateLine.SubexpIndex("preTemplate")]
				templateKey := matches[regexTemplateLine.SubexpIndex("template")]
				postTemplate := matches[regexTemplateLine.SubexpIndex("postTemplate")]

				template := templateMap[templateKey]

				// Check if the template is nil (present), use the original templateKey if not (so that it is not replaced).
				value := templateKey
				if template != nil {
					value = template.Value

					// Check if the value is a file type and load the value contents from the file
					if template.Type == api.FileVariableType && value != "" {
						if isText, err := helpers.IsTextFile(value); err != nil || !isText {
							nonTextWarning := fmt.Sprintf("Refusing to load a non-text file for templating %s", templateKey)
							vc.logger.Warn(nonTextWarning)
							lineBuilder.WriteString(preTemplate)
							lineBuilder.WriteString(templateKey)
							line = postTemplate
							continue
						}

						contents, err := os.ReadFile(value)
						if err != nil {
							unableToReadWarning := fmt.Sprintf("Unable to read file for templating - skipping: %s", err.Error())
							vc.logger.Warn(unableToReadWarning)
							lineBuilder.WriteString(preTemplate)
							lineBuilder.WriteString(templateKey)
							line = postTemplate
							continue
						}

						value = string(contents)
					}

					// Check if the value is autoIndented and add the correct spacing
					if template.AutoIndent {
						indent := fmt.Sprintf("\n%s", strings.Repeat(" ", len(preTemplate)))
						value = strings.ReplaceAll(value, "\n", indent)
					}
				}

				// Add the processed text and continue processing the line
				lineBuilder.WriteString(preTemplate)
				lineBuilder.WriteString(value)
				line = postTemplate
			}
			text.WriteString(lineBuilder.String())
			text.WriteByte('\n')
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("reading text template %s: %w", path, readErr)
		}
	}

	err = os.WriteFile(path, []byte(text.String()), helpers.ReadWriteUser)
	if err != nil {
		return err
	}
	return nil
}
