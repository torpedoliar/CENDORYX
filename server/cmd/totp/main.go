package main

import (
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

// Dev utility: print the current TOTP code for a base32 secret.
//
//	go run ./cmd/totp -secret <BASE32>
func main() {
	secret := flag.String("secret", "", "base32 TOTP secret")
	flag.Parse()
	if *secret == "" {
		log.Fatal("missing -secret")
	}
	code, err := auth.TOTPCode(*secret, uint64(time.Now().Unix()/30))
	if err != nil {
		log.Fatalf("code: %v", err)
	}
	fmt.Println(code)
}
