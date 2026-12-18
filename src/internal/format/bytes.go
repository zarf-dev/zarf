// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package format provides shared formatting functions.
package format

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

type unit struct {
	name string
	size float64
}

var (
	gigabyte = unit{
		name: "GB",
		size: 1000000000,
	}
	megabyte = unit{
		name: "MB",
		size: 1000000,
	}
	kilobyte = unit{
		name: "KB",
		size: 1000,
	}
	unitByte = unit{
		name: "Byte",
	}
)

// RoundUp rounds a float64 to the given number of decimal places.
func RoundUp(input float64, places int) float64 {
	pow := math.Pow(10, float64(places))
	digit := pow * input
	round := math.Ceil(digit)
	return round / pow
}

// ByteFormat formats a number of bytes into a human-readable string.
func ByteFormat(in float64, precision int) string {
	if precision <= 0 {
		precision = 1
	}

	var v float64
	var u string

	// https://www.techtarget.com/searchstorage/definition/mebibyte-MiB
	switch {
	case gigabyte.size <= in:
		v = RoundUp(in/gigabyte.size, precision)
		u = gigabyte.name
	case megabyte.size <= in:
		v = RoundUp(in/megabyte.size, precision)
		u = megabyte.name
	case kilobyte.size <= in:
		v = RoundUp(in/kilobyte.size, precision)
		u = kilobyte.name
	default:
		v = in
		u = unitByte.name
	}

	// NOTE(mkcp): Negative bytes are nonsense, but it's more robust for inputs without erroring.
	if v < -1 || 1 < v {
		u += "s"
	}

	vFmt := strconv.FormatFloat(v, 'f', precision, 64)
	return vFmt + " " + u
}

// ParseBytes parses a whole byte count within int64 range. A plain number or
// the B suffix specifies bytes. Decimal suffixes are kB, KB, MB, GB, TB, PB,
// and EB. Binary suffixes are KiB, MiB, GiB, TiB, PiB, and EiB.
//
// Suffixes are case-sensitive. [Kubernetes quantity] suffixes such as k, M,
// and Mi are also accepted. Decimal exponent notation is unsupported.
//
// [Kubernetes quantity]: https://kubernetes.io/docs/reference/kubernetes-api/definitions/quantity-resource/
func ParseBytes(value string) (int64, error) {
	number := strings.TrimRight(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	switch value[len(number):] {
	case "KB", "kB":
		value = number + "k"
	case "B", "MB", "GB", "TB", "PB", "EB", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB":
		value = strings.TrimSuffix(value, "B")
	}

	if bytes, err := strconv.ParseInt(value, 10, 64); err == nil {
		return bytes, nil
	}

	if !strings.ContainsAny(number, "0123456789") {
		return 0, errors.New("size must contain a number")
	}
	if strings.ContainsAny(number, "eE") {
		return 0, errors.New("use a byte unit instead of a decimal exponent")
	}
	quantity, err := resource.ParseQuantity(value)
	if err != nil {
		return 0, err
	}

	// Kubernetes clamps out-of-range binary quantities to ±MaxInt64.
	if quantity.Format == resource.BinarySI &&
		(quantity.CmpInt64(math.MaxInt64) == 0 || quantity.CmpInt64(-math.MaxInt64) == 0) {
		return 0, strconv.ErrRange
	}
	if quantity.CmpInt64(math.MinInt64) < 0 || quantity.CmpInt64(math.MaxInt64) > 0 {
		return 0, strconv.ErrRange
	}

	bytes := quantity.Value()
	if quantity.CmpInt64(bytes) != 0 {
		return 0, errors.New("size must resolve to a whole number of bytes")
	}
	return bytes, nil
}
