// Command testapk writes a synthetic signed agent APK (test certificate) for local E2E runs.
//
//	go run ./dev/testapk <out.apk>
package main

import (
	"log"
	"os"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: testapk <out.apk>")
	}
	apk, _ := apkinfotest.Signed("id.cendoryx.agent", 1, "0.0.1-e2e")
	if err := os.WriteFile(os.Args[1], apk, 0o600); err != nil {
		log.Fatal(err)
	}
}
