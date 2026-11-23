package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/backup"
)

func decryptBootstrap(args []string) {
	fs := flag.NewFlagSet("decrypt-bootstrap", flag.ExitOnError)
	pass := fs.String("passphrase", "", "backup passphrase (default: CENDORYX_BACKUP_PASSPHRASE)")
	if err := fs.Parse(args); err != nil {
		log.Fatalf("parse flags: %v", err)
	}
	if fs.NArg() != 2 {
		log.Fatal("usage: cendoryx-admin decrypt-bootstrap [--passphrase <pass>] <in.enc> <out.conf>")
	}
	p := *pass
	if p == "" {
		p = strings.TrimSpace(os.Getenv("CENDORYX_BACKUP_PASSPHRASE"))
		if p == "" {
			p = os.Getenv("CENDORYX_BACKUP_PASSPHRASE")
		}
	}
	if p == "" {
		log.Fatal("backup passphrase required via --passphrase or CENDORYX_BACKUP_PASSPHRASE")
	}
	sealed, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		log.Fatalf("read %s: %v", fs.Arg(0), err)
	}
	plain, err := backup.OpenBootstrap(sealed, p)
	if err != nil {
		log.Fatalf("decrypt bootstrap: %v", err)
	}
	if err := os.WriteFile(fs.Arg(1), plain, 0o600); err != nil {
		log.Fatalf("write %s: %v", fs.Arg(1), err)
	}
	fmt.Printf("decrypted %s -> %s (%d bytes)\n", fs.Arg(0), fs.Arg(1), len(plain))
}
