// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package logger

// RedactError replaces an error's text with a safe message and preserves
// its cause for errors.Is and errors.As. A nil error stays nil.
func RedactError(err error, message string) error {
	if err == nil {
		return nil
	}
	return &redactedError{cause: err, message: message}
}

type redactedError struct {
	cause   error
	message string
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.cause }
