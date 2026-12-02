//go:build !windows

package executor

func managedPlatformReadClose(error) bool { return false }
