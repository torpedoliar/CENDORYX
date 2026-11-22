//go:build !windows

package main

// runAsService is the Windows service path; elsewhere systemd runs the console mode.
func runAsService() bool { return false }
