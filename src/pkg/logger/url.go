// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

import (
	"errors"
	"fmt"
	"net/url"
)

// CleanURL returns only the scheme and host (including port) of an HTTP(S)
// URL for logging. It returns an empty string for invalid or unsupported URLs.
func CleanURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host}).String()
}

// CleanURLError adds a cleaned endpoint to an error and hides the text of
// wrapped URL errors, which can contain credentials. It preserves the cause.
func CleanURLError(err error, rawURL string) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = RedactError(err, "HTTP request failed")
	}
	if endpoint := CleanURL(rawURL); endpoint != "" {
		return fmt.Errorf("%w (%s)", err, endpoint)
	}
	return err
}
