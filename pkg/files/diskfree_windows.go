//go:build windows

package files

import "errors"

// FreeSpace is not implemented on Windows; callers treat the error as
// "unknown" and skip the check.
func FreeSpace(path string) (uint64, error) {
	return 0, errors.New("free space check not supported on this platform")
}
