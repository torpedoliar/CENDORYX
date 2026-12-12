package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/backup"
)

func encryptBootstrap(args []string) {
	if err := runEncryptBootstrap(args); err != nil {
		log.Fatalf("encrypt bootstrap: %v", err)
	}
}

func decryptBootstrap(args []string) {
	if err := runDecryptBootstrap(args); err != nil {
		log.Fatalf("decrypt bootstrap: %v", err)
	}
}

func parseBootstrapArgs(cmdName string, args []string, allowArgvPassphrase bool) (passFile string, passFD int, argvPass string, pos []string, err error) {
	passFD = -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			pos = append(pos, args[i+1:]...)
			return passFile, passFD, argvPass, pos, nil
		case a == "--passphrase" || a == "-passphrase" || strings.HasPrefix(a, "--passphrase=") || strings.HasPrefix(a, "-passphrase="):
			if !allowArgvPassphrase {
				return "", -1, "", nil, fmt.Errorf("%s: --passphrase in argv is rejected; use --passphrase-file, --passphrase-fd, or CENDORYX_BACKUP_PASSPHRASE", cmdName)
			}
			if a == "--passphrase" || a == "-passphrase" {
				if i+1 >= len(args) {
					return "", -1, "", nil, fmt.Errorf("%s: --passphrase requires a value", cmdName)
				}
				argvPass = args[i+1]
				i++
			} else {
				_, val, _ := strings.Cut(a, "=")
				argvPass = val
			}
		case a == "--passphrase-file" || a == "-passphrase-file":
			if i+1 >= len(args) {
				return "", -1, "", nil, fmt.Errorf("%s: --passphrase-file requires a path", cmdName)
			}
			passFile = args[i+1]
			i++
		case strings.HasPrefix(a, "--passphrase-file=") || strings.HasPrefix(a, "-passphrase-file="):
			_, val, _ := strings.Cut(a, "=")
			passFile = val
		case a == "--passphrase-fd" || a == "-passphrase-fd":
			if i+1 >= len(args) {
				return "", -1, "", nil, fmt.Errorf("%s: --passphrase-fd requires a file descriptor", cmdName)
			}
			n, perr := strconv.Atoi(args[i+1])
			if perr != nil || n < 0 {
				return "", -1, "", nil, fmt.Errorf("%s: invalid --passphrase-fd", cmdName)
			}
			passFD = n
			i++
		case strings.HasPrefix(a, "--passphrase-fd=") || strings.HasPrefix(a, "-passphrase-fd="):
			_, val, _ := strings.Cut(a, "=")
			n, perr := strconv.Atoi(val)
			if perr != nil || n < 0 {
				return "", -1, "", nil, fmt.Errorf("%s: invalid --passphrase-fd", cmdName)
			}
			passFD = n
		case a == "-":
			pos = append(pos, a)
		case strings.HasPrefix(a, "-"):
			return "", -1, "", nil, fmt.Errorf("%s: unknown flag %s", cmdName, a)
		default:
			pos = append(pos, a)
		}
	}
	return passFile, passFD, argvPass, pos, nil
}

func resolveBootstrapPassphrase(passFile string, passFD int, argvPass string) (string, error) {
	if passFile != "" && passFD >= 0 {
		return "", errors.New("specify only one of --passphrase-file or --passphrase-fd")
	}
	if argvPass != "" {
		return argvPass, nil
	}
	if passFile != "" {
		info, err := os.Lstat(passFile)
		if err != nil {
			return "", fmt.Errorf("stat --passphrase-file: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", errors.New("--passphrase-file must be a regular file, not a symlink")
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			return "", errors.New("--passphrase-file permissions are too open (require 0600 or stricter)")
		}
		raw, err := os.ReadFile(passFile)
		if err != nil {
			return "", fmt.Errorf("read --passphrase-file: %w", err)
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	if passFD >= 0 {
		if runtime.GOOS == "windows" {
			return "", errors.New("--passphrase-fd is only supported on Unix; use --passphrase-file or CENDORYX_BACKUP_PASSPHRASE")
		}
		f := os.NewFile(uintptr(passFD), "passphrase-fd")
		if f == nil {
			return "", errors.New("invalid --passphrase-fd")
		}
		if passFD > 2 {
			defer func() { _ = f.Close() }()
		}
		raw, err := io.ReadAll(io.LimitReader(f, 64*1024))
		if err != nil {
			return "", fmt.Errorf("read --passphrase-fd: %w", err)
		}
		return strings.TrimRight(string(raw), "\r\n"), nil
	}
	return os.Getenv("CENDORYX_BACKUP_PASSPHRASE"), nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cdx-bootstrap-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(mode); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, mode)
	}
	return nil
}

func runEncryptBootstrap(args []string) error {
	passFile, passFD, _, pos, err := parseBootstrapArgs("encrypt-bootstrap", args, false)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: encrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n>] <in.conf|-> <out.conf.enc|->")
	}
	pass, err := resolveBootstrapPassphrase(passFile, passFD, "")
	if err != nil {
		return err
	}
	pass = strings.TrimSpace(pass)
	if len(pass) < 12 {
		return errors.New("backup passphrase must be at least 12 characters")
	}
	var plain []byte
	if pos[0] == "-" {
		plain, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
	} else {
		plain, err = os.ReadFile(pos[0])
	}
	if err != nil {
		return err
	}
	sealed, err := backup.SealBootstrap(plain, pass)
	if err != nil {
		return err
	}
	if pos[1] == "-" {
		_, err = os.Stdout.Write(sealed)
		return err
	}
	return writeFileAtomic(pos[1], sealed, 0o600)
}

func runDecryptBootstrap(args []string) error {
	passFile, passFD, argvPass, pos, err := parseBootstrapArgs("decrypt-bootstrap", args, true)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: decrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n> | --passphrase <pass>] <in.enc|-> <out.conf|->")
	}
	pass, err := resolveBootstrapPassphrase(passFile, passFD, argvPass)
	if err != nil {
		return err
	}
	if pass == "" {
		return errors.New("backup passphrase required via --passphrase-file, --passphrase-fd, --passphrase, or CENDORYX_BACKUP_PASSPHRASE")
	}
	var sealed []byte
	if pos[0] == "-" {
		sealed, err = io.ReadAll(io.LimitReader(os.Stdin, 32<<20))
	} else {
		sealed, err = os.ReadFile(pos[0])
	}
	if err != nil {
		return err
	}
	plain, err := backup.OpenBootstrap(sealed, pass)
	if err != nil {
		return err
	}
	if pos[1] == "-" {
		_, err = os.Stdout.Write(plain)
		return err
	}
	if err := writeFileAtomic(pos[1], plain, 0o600); err != nil {
		return err
	}
	fmt.Printf("decrypted %s -> %s (%d bytes)\n", pos[0], pos[1], len(plain))
	return nil
}
