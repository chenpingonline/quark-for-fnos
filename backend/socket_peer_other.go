//go:build !linux

package main

// The fnOS service lifecycle runs only on Linux.
func socketPeerMatches(path, rawPID string) bool { return false }
