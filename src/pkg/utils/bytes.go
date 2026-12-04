// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

package utils

import "github.com/zarf-dev/zarf/src/internal/format"

// RoundUp rounds a float64 to the given number of decimal places.
func RoundUp(input float64, places int) float64 {
	return format.RoundUp(input, places)
}

// ByteFormat formats a number of bytes into a human-readable string.
func ByteFormat(in float64, precision int) string {
	return format.ByteFormat(in, precision)
}
