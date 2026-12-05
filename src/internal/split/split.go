// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2021-Present The Zarf Authors

// Package split splits and re-assembles files
package split

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/zarf-dev/zarf/src/pkg/logger"
)

// SplitFileMetadata contains info about a split file.
type SplitFileMetadata struct {
	// The sha256sum of the file
	Sha256Sum string
	// The size of the file in bytes
	Bytes int64
	// The number of parts the file is split into
	Count int
}

// MaxParts is the largest number of data parts SplitFile writes. Part file names use a three digit index
// (part001 through part999), with part000 reserved for the metadata.
const MaxParts = 999

// SplitFile splits a file into several parts and returns the path to part000
// part000 always holds the splitFileMetadata. The remaining parts hold a chunkSize number of bytes of the original file.
func SplitFile(ctx context.Context, srcPath string, chunkSize int) (_ string, err error) {
	if chunkSize <= 0 {
		return "", fmt.Errorf("chunk size must be greater than 0, got %d", chunkSize)
	}
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if parts := PartCount(srcInfo.Size(), int64(chunkSize)); parts > MaxParts {
		return "", fmt.Errorf("splitting %d bytes into %d byte chunks needs %d parts, more than the maximum of %d", srcInfo.Size(), chunkSize, parts, MaxParts)
	}

	// Remove any existing split files
	existingChunks, err := filepath.Glob(srcPath + ".part*")
	if err != nil {
		return "", err
	}
	for _, chunk := range existingChunks {
		err := os.Remove(chunk)
		if err != nil {
			return "", err
		}
	}
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	// Ensure we close our sourcefile, even if we error out.
	defer func() {
		err2 := srcFile.Close()
		// Ignore if file is already closed
		if !errors.Is(err2, os.ErrClosed) {
			err = errors.Join(err, err2)
		}
	}()

	fi, err := srcFile.Stat()
	if err != nil {
		return "", err
	}

	hash := sha256.New()
	fileCount := 0
	for {
		path := fmt.Sprintf("%s.part%03d", srcPath, fileCount+1)

		// Wrap the loop body in a closure so the deferred dstFile.Close runs
		// at the end of each iteration, not when SplitFile returns. Without
		// this, every chunk's file handle stays open until the function exits.
		written, copyErr, loopErr := func() (written int64, copyErr error, err error) {
			dstFile, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0644)
			if err != nil {
				return 0, nil, err
			}
			defer func() {
				err2 := dstFile.Close()
				// Ignore if file is already closed
				if !errors.Is(err2, os.ErrClosed) {
					err = errors.Join(err, err2)
				}
			}()

			written, copyErr = io.CopyN(dstFile, srcFile, int64(chunkSize))
			if copyErr != nil && !errors.Is(copyErr, io.EOF) {
				return 0, nil, copyErr
			}

			_, err = dstFile.Seek(0, io.SeekStart)
			if err != nil {
				return 0, nil, err
			}
			_, err = io.Copy(hash, dstFile)
			if err != nil {
				return 0, nil, err
			}

			// EOF error could be returned on 0 bytes written.
			if written == 0 {
				// NOTE(mkcp): We have to close the file before removing it or windows will break with a file-in-use err.
				err = dstFile.Close()
				if err != nil {
					return 0, nil, err
				}
				err = os.Remove(path)
				if err != nil {
					return 0, nil, err
				}
			}

			return written, copyErr, nil
		}()

		if loopErr != nil {
			return "", loopErr
		}

		if written == 0 {
			break
		}

		fileCount++
		if errors.Is(copyErr, io.EOF) {
			break
		}
	}

	// Remove original file
	// NOTE(mkcp): We have to close the file before removing or windows can break with a file-in-use err.
	err = srcFile.Close()
	if err != nil {
		return "", err
	}
	err = os.Remove(srcPath)
	if err != nil {
		return "", err
	}

	// Write header file
	data := SplitFileMetadata{
		Count:     fileCount,
		Bytes:     fi.Size(),
		Sha256Sum: fmt.Sprintf("%x", hash.Sum(nil)),
	}
	b, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("unable to marshal the split package data: %w", err)
	}
	path := fmt.Sprintf("%s.part000", srcPath)
	if err := os.WriteFile(path, b, 0644); err != nil {
		return "", fmt.Errorf("unable to write the file %s: %w", path, err)
	}
	logger.From(ctx).Info("package split across files", "count", fileCount+1)
	return path, nil
}

// partInfix separates the original file name from a split part's index, as in "pkg.tar.zst.part001".
const partInfix = ".part"

// PartCount returns the number of data parts SplitFile produces for a file of size bytes split into chunkSize chunks.
func PartCount(size, chunkSize int64) int64 {
	if size <= 0 || chunkSize <= 0 {
		return 0
	}
	return (size + chunkSize - 1) / chunkSize
}

// partIndex returns the numeric index encoded in a split part's file name.
func partIndex(path string) (int, error) {
	i := strings.LastIndex(path, partInfix)
	if i < 0 {
		return 0, fmt.Errorf("%s is not a split part file", path)
	}
	idx, err := strconv.Atoi(path[i+len(partInfix):])
	if err != nil || idx < 0 {
		return 0, fmt.Errorf("%s does not end in a numeric part index", path)
	}
	return idx, nil
}

// orderSplitFiles sorts split part files by their numeric index and checks that the indexes run from 0 without gaps.
// Sorting the names as plain strings would place part1000 between part100 and part101.
func orderSplitFiles(splitFiles []string) ([]string, error) {
	type part struct {
		path  string
		index int
	}
	parts := make([]part, 0, len(splitFiles))
	for _, path := range splitFiles {
		idx, err := partIndex(path)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part{path: path, index: idx})
	}
	slices.SortFunc(parts, func(a, b part) int {
		return a.index - b.index
	})

	ordered := make([]string, 0, len(parts))
	for i, p := range parts {
		if p.index != i {
			return nil, fmt.Errorf("split parts are not contiguous: expected part %03d, found %s", i, filepath.Base(p.path))
		}
		ordered = append(ordered, p.path)
	}
	return ordered, nil
}

// ReassembleFile takes a directory containing split files, reassembles those files into the destination, then the split files.
// The reassembled file is checked against the size and sha256 recorded in part000; on a mismatch an error is returned and the split files are kept.
func ReassembleFile(src, dest string) (err error) {
	pattern := strings.Replace(src, ".part000", ".part*", 1)
	splitFiles, err := filepath.Glob(pattern)
	if err != nil {
		return fmt.Errorf("unable to find split tarball files: %w", err)
	}
	if len(splitFiles) == 0 {
		return fmt.Errorf("no split files with pattern %s found", pattern)
	}
	splitFiles, err = orderSplitFiles(splitFiles)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(splitFiles[0])
	if err != nil {
		return err
	}
	var meta SplitFileMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return err
	}
	expected := len(splitFiles) - 1
	if meta.Count != expected {
		return fmt.Errorf("split parts mismatch: expected %d, got %d", expected, meta.Count)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, out.Close())
	}()

	hash := sha256.New()
	w := io.MultiWriter(out, hash)
	var written int64
	for _, part := range splitFiles[1:] {
		// Create a new scope for the file so the defer close happens during each loop rather than once the function completes
		n, err := func() (n int64, err error) {
			f, err := os.Open(part)
			if err != nil {
				return 0, err
			}
			defer func() {
				err = errors.Join(err, f.Close())
			}()

			return io.Copy(w, f)
		}()
		if err != nil {
			return err
		}
		written += n
	}

	if written != meta.Bytes {
		return fmt.Errorf("reassembled file size mismatch: expected %d bytes, got %d", meta.Bytes, written)
	}
	// Sha256Sum is always written by SplitFile; tolerate an empty value rather than reject hand-made metadata.
	if meta.Sha256Sum != "" {
		if actual := fmt.Sprintf("%x", hash.Sum(nil)); actual != meta.Sha256Sum {
			return fmt.Errorf("reassembled file sha256 mismatch: expected %s, got %s", meta.Sha256Sum, actual)
		}
	}

	for _, file := range splitFiles {
		err := os.Remove(file)
		if err != nil {
			return err
		}
	}

	return nil
}
