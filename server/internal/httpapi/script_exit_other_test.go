//go:build !windows

package httpapi

func exitCodeSet(int) (int, bool) { return 0, false }
