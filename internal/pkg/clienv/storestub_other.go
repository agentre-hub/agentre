//go:build !windows

package clienv

// isStoreStub: only Windows ships Microsoft Store placeholders.
func isStoreStub(string) bool { return false }
