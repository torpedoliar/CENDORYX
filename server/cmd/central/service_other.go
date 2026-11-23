//go:build !windows

package main

func runAsService(_ string) bool { return false }
