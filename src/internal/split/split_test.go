// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors
package split

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		fileSize             int
		chunkSize            int
		expectedFileSize     int64
		expectedLastFileSize int64
		expectedFileCount    int
		expectedSha256Sum    string
	}{
		{
			name:                 "split evenly",
			fileSize:             2048,
			chunkSize:            16,
			expectedFileSize:     16,
			expectedLastFileSize: 16,
			expectedFileCount:    128,
			expectedSha256Sum:    "93ecad679eff0df493aaf5d7d615211b0f1d7a919016efb15c98f0b8efb1ba43",
		},
		{
			name:                 "split with remainder",
			fileSize:             2048,
			chunkSize:            10,
			expectedFileSize:     10,
			expectedLastFileSize: 8,
			expectedFileCount:    205,
			expectedSha256Sum:    "fe8460f4d53d3578aa37191acf55b3db7bbcb706056f4b6b02a0c70f24b0d95a",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			name := "random"
			p := filepath.Join(dir, name)
			f, err := os.Create(p)
			require.NoError(t, err)
			b := make([]byte, tt.fileSize)
			for i := range tt.fileSize {
				b[i] = byte(tt.chunkSize)
			}
			require.NoError(t, err)
			_, err = f.Write(b)
			require.NoError(t, err)
			err = f.Close()
			require.NoError(t, err)

			path, err := SplitFile(context.Background(), p, tt.chunkSize)
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("%s.part000", p), path)

			_, err = os.Stat(p)
			require.ErrorIs(t, err, os.ErrNotExist)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, entries, tt.expectedFileCount+1)
			for i, entry := range entries[1:] {
				require.Equal(t, fmt.Sprintf("%s.part%03d", name, i+1), entry.Name())

				fi, err := entry.Info()
				require.NoError(t, err)
				if i == len(entries)-2 {
					require.Equal(t, tt.expectedLastFileSize, fi.Size())
				} else {
					require.Equal(t, tt.expectedFileSize, fi.Size())
				}
			}

			b, err = os.ReadFile(filepath.Join(dir, fmt.Sprintf("%s.part000", name)))
			require.NoError(t, err)
			var data SplitFileMetadata
			err = json.Unmarshal(b, &data)
			require.NoError(t, err)
			require.Equal(t, tt.expectedFileCount, data.Count)
			require.Equal(t, int64(tt.fileSize), data.Bytes)
			require.Equal(t, tt.expectedSha256Sum, data.Sha256Sum)
		})
	}
}

func TestSplitDeleteExistingFiles(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	inputFilename := filepath.Join(tempDir, "testfile.txt")
	data := make([]byte, 50)
	err := os.WriteFile(inputFilename, data, 0644)
	require.NoError(t, err)
	// Create many fake split files
	for i := range 15 {
		f, err := os.Create(fmt.Sprintf("%s.part%03d", inputFilename, i))
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}

	chunkSize := 20
	_, err = SplitFile(context.Background(), inputFilename, chunkSize)
	require.NoError(t, err)

	entries, err := os.ReadDir(tempDir)
	require.NoError(t, err)
	// Verify only header file + 3 data files remain, and not the 15 test split files
	require.Len(t, entries, 4)
}

// testData returns size bytes of non-repeating content, so parts written in the wrong order produce a different file.
func testData(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// writeParts writes data as split parts next to dir/name the same way SplitFile does, without SplitFile's part limit.
// It returns the path to part000.
func writeParts(t *testing.T, dir, name string, data []byte, chunkSize int) string {
	t.Helper()
	base := filepath.Join(dir, name)
	count := 0
	for start := 0; start < len(data); start += chunkSize {
		end := min(start+chunkSize, len(data))
		count++
		require.NoError(t, os.WriteFile(fmt.Sprintf("%s.part%03d", base, count), data[start:end], 0o644))
	}
	meta, err := json.Marshal(SplitFileMetadata{
		Count:     count,
		Bytes:     int64(len(data)),
		Sha256Sum: fmt.Sprintf("%x", sha256.Sum256(data)),
	})
	require.NoError(t, err)
	part0 := base + ".part000"
	require.NoError(t, os.WriteFile(part0, meta, 0o644))
	return part0
}

func TestPartCount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		size      int64
		chunkSize int64
		expected  int64
	}{
		{name: "empty file", size: 0, chunkSize: 10, expected: 0},
		{name: "smaller than one chunk", size: 5, chunkSize: 10, expected: 1},
		{name: "exactly one chunk", size: 10, chunkSize: 10, expected: 1},
		{name: "one byte over a chunk", size: 11, chunkSize: 10, expected: 2},
		{name: "evenly divisible", size: 2048, chunkSize: 16, expected: 128},
		{name: "with remainder", size: 2048, chunkSize: 10, expected: 205},
		{name: "exactly the maximum", size: 999 * 10, chunkSize: 10, expected: 999},
		{name: "remainder past the maximum", size: 999*10 + 1, chunkSize: 10, expected: 1000},
		{name: "zero chunk size", size: 10, chunkSize: 0, expected: 0},
		{name: "negative chunk size", size: 10, chunkSize: -1, expected: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, PartCount(tt.size, tt.chunkSize))
		})
	}
}

func TestSplitFileRejectsTooManyParts(t *testing.T) {
	t.Parallel()

	// 999 full chunks plus one byte: size/chunkSize is 999, but 1000 parts are needed.
	chunkSize := 2
	dir := t.TempDir()
	src := filepath.Join(dir, "pkg.tar.zst")
	require.NoError(t, os.WriteFile(src, testData(MaxParts*chunkSize+1), 0o644))

	_, err := SplitFile(context.Background(), src, chunkSize)
	require.ErrorContains(t, err, "more than the maximum of 999")

	// The original file must be left untouched and no parts written.
	require.FileExists(t, src)
	parts, err := filepath.Glob(src + ".part*")
	require.NoError(t, err)
	require.Empty(t, parts)
}

func TestSplitFileRejectsInvalidChunkSize(t *testing.T) {
	t.Parallel()

	for _, chunkSize := range []int{0, -1} {
		dir := t.TempDir()
		src := filepath.Join(dir, "pkg.tar.zst")
		require.NoError(t, os.WriteFile(src, testData(10), 0o644))

		_, err := SplitFile(context.Background(), src, chunkSize)
		require.ErrorContains(t, err, "chunk size must be greater than 0")
		require.FileExists(t, src)
	}
}

func TestSplitAndReassembleRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		size      int
		chunkSize int
	}{
		{name: "single part", size: 5, chunkSize: 10},
		{name: "evenly divisible", size: 2048, chunkSize: 16},
		{name: "with remainder", size: 2048, chunkSize: 10},
		{name: "exactly the maximum number of parts", size: MaxParts * 2, chunkSize: 2},
		{name: "maximum number of parts with remainder", size: (MaxParts-1)*2 + 1, chunkSize: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			src := filepath.Join(dir, "pkg.tar.zst")
			data := testData(tt.size)
			require.NoError(t, os.WriteFile(src, data, 0o644))

			part0, err := SplitFile(context.Background(), src, tt.chunkSize)
			require.NoError(t, err)

			dest := filepath.Join(dir, "reassembled.tar.zst")
			require.NoError(t, ReassembleFile(part0, dest))

			got, err := os.ReadFile(dest)
			require.NoError(t, err)
			require.Equal(t, data, got)

			parts, err := filepath.Glob(src + ".part*")
			require.NoError(t, err)
			require.Empty(t, parts, "split files should be removed after a successful reassembly")
		})
	}
}

func TestReassembleFileOrdersPartsNumerically(t *testing.T) {
	t.Parallel()

	// Packages split by earlier versions could end in part1000, which sorts between part100 and part101 as a string.
	chunkSize := 2
	data := testData((MaxParts+1)*chunkSize - 1)
	dir := t.TempDir()
	part0 := writeParts(t, dir, "pkg.tar.zst", data, chunkSize)
	require.FileExists(t, filepath.Join(dir, "pkg.tar.zst.part1000"))

	dest := filepath.Join(dir, "reassembled.tar.zst")
	require.NoError(t, ReassembleFile(part0, dest))

	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestReassembleFileDetectsCorruption(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		corrupt     func(t *testing.T, base string)
		expectedErr string
	}{
		{
			name: "part content changed",
			corrupt: func(t *testing.T, base string) {
				require.NoError(t, os.WriteFile(base+".part002", []byte{0xff, 0xff}, 0o644))
			},
			expectedErr: "sha256 mismatch",
		},
		{
			name: "part truncated",
			corrupt: func(t *testing.T, base string) {
				require.NoError(t, os.WriteFile(base+".part002", []byte{0xff}, 0o644))
			},
			expectedErr: "size mismatch",
		},
		{
			name: "part missing",
			corrupt: func(t *testing.T, base string) {
				require.NoError(t, os.Remove(base+".part002"))
			},
			expectedErr: "expected part 002",
		},
		{
			name: "part count does not match metadata",
			corrupt: func(t *testing.T, base string) {
				require.NoError(t, os.WriteFile(base+".part004", []byte{0x01}, 0o644))
			},
			expectedErr: "split parts mismatch: expected 4, got 3",
		},
		{
			name: "file name without a numeric index",
			corrupt: func(t *testing.T, base string) {
				require.NoError(t, os.WriteFile(base+".part002.bak", []byte{0x01}, 0o644))
			},
			expectedErr: "does not end in a numeric part index",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			base := filepath.Join(dir, "pkg.tar.zst")
			part0 := writeParts(t, dir, "pkg.tar.zst", testData(6), 2)
			tt.corrupt(t, base)

			partsBefore, err := filepath.Glob(base + ".part*")
			require.NoError(t, err)

			err = ReassembleFile(part0, filepath.Join(dir, "reassembled.tar.zst"))
			require.ErrorContains(t, err, tt.expectedErr)

			// The split files must be kept so the package can still be recovered.
			partsAfter, err := filepath.Glob(base + ".part*")
			require.NoError(t, err)
			require.ElementsMatch(t, partsBefore, partsAfter)
		})
	}
}

func TestReassembleFileWithoutChecksum(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	data := testData(6)
	part0 := writeParts(t, dir, "pkg.tar.zst", data, 2)
	meta, err := json.Marshal(SplitFileMetadata{Count: 3, Bytes: int64(len(data))})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(part0, meta, 0o644))

	dest := filepath.Join(dir, "reassembled.tar.zst")
	require.NoError(t, ReassembleFile(part0, dest))
	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, data, got)
}
