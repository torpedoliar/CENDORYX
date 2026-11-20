//go:build windows

package main

// The suite runs unelevated: let the test runner (the file owner) keep access to the
// state files it writes. Production keeps SYSTEM + Administrators only.
func init() {
	secretDirSDDL += "(A;OICI;FA;;;OW)"
	secretFileSDDL += "(A;;FA;;;OW)"
}
