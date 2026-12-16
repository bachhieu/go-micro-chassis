//go:build !windows

package platform

import "os"

// enableANSI is only needed on Windows.
func enableANSI(*os.File) bool { return true }
