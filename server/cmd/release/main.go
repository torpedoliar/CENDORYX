// Command release manages Ed25519 signed Cendoryx release manifests (pilot plan Task 15):
//
//	release keygen -key-id r1 -priv-out keys/release-signing.key -pub-out keys/release-signing.pub
//	release sign   -product cendoryx -version 0.2.0 -channel pilot -min-from 0.1.0 -dir dist -key keys/release-signing.key -key-id r1 -out manifest.json [files...]
//	release verify -manifest manifest.json -dir dist [-pub r1:...]
//	release upload -url https://license.example -token cdxrel_... -manifest manifest.json -dir dist
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: release <keygen|sign|verify|upload> [flags]")
	}
	sub := os.Args[1]
	args := os.Args[2:]
	var err error
	switch sub {
	case "keygen":
		err = runKeygen(args)
	case "sign":
		err = runSign(args)
	case "verify":
		err = runVerify(args)
	case "upload":
		err = runUpload(args)
	default:
		err = fmt.Errorf("unknown subcommand %q (expected keygen, sign, verify, upload)", sub)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func runKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	keyID := fs.String("key-id", "r1", "release key identifier")
	privOut := fs.String("priv-out", "", "path to write base64 Ed25519 private seed")
	pubOut := fs.String("pub-out", "", "path to write <key_id>:<base64> public key entry")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *privOut == "" || *pubOut == "" {
		return errors.New("-priv-out and -pub-out are required")
	}
	priv, pubEntry, err := release.GenerateSigningKeyPair(*keyID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*privOut), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*pubOut), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*privOut, []byte(release.EncodePrivateKey(priv)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(*pubOut, []byte(pubEntry+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("GENERATED key_id=%s pub=%s\n", *keyID, pubEntry)
	return nil
}

func runSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	product := fs.String("product", release.ProductCendoryx, "cendoryx | cendoryx-license-server")
	version := fs.String("version", "", "release version (e.g. 0.2.0)")
	channel := fs.String("channel", release.ChannelPilot, "pilot | stable")
	minFrom := fs.String("min-from", "", "minimum version allowed for direct upgrade")
	notes := fs.String("notes", "", "release notes text")
	notesFile := fs.String("notes-file", "", "path to release notes text file (overrides -notes)")
	security := fs.Bool("security", false, "mark release as a security release (first line [security])")
	dir := fs.String("dir", "", "directory containing artifact files")
	keyPath := fs.String("key", "", "path to release signing private key (base64 seed)")
	keyID := fs.String("key-id", "r1", "signing key id")
	outPath := fs.String("out", "", "output manifest JSON path")
	minAndroidCode := fs.Int64("min-android-version-code", 0, "reject if APK versionCode <= this value")
	releasedAt := fs.String("released-at", "", "RFC3339 timestamp (defaults to UTC now)")
	dockerRefsPath := fs.String("docker-refs", "", "optional JSON array of docker refs and offline tar.gz archives")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version == "" || *dir == "" || *keyPath == "" || *outPath == "" {
		return errors.New("-version, -dir, -key, and -out are required")
	}
	rawKey, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	priv, err := release.ParsePrivateKey(string(rawKey))
	if err != nil {
		return err
	}
	ts := strings.TrimSpace(*releasedAt)
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}

	type dockerArchiveRef struct {
		Arch    string `json:"arch"`
		File    string `json:"file"`
		ImageID string `json:"image_id"`
	}
	type dockerRefEntry struct {
		Variant  string             `json:"variant"`
		Ref      string             `json:"ref"`
		Digest   string             `json:"digest"`
		Archives []dockerArchiveRef `json:"archives"`
	}
	var dockerRefs []dockerRefEntry
	dockerArchiveFiles := map[string]bool{}
	if strings.TrimSpace(*dockerRefsPath) != "" {
		rawRefs, err := os.ReadFile(*dockerRefsPath)
		if err != nil {
			return fmt.Errorf("read -docker-refs: %w", err)
		}
		if err := json.Unmarshal(rawRefs, &dockerRefs); err != nil {
			return fmt.Errorf("parse -docker-refs: %w", err)
		}
		for _, entry := range dockerRefs {
			for _, arch := range entry.Archives {
				dockerArchiveFiles[filepath.Base(arch.File)] = true
			}
		}
	}

	files := fs.Args()
	if len(files) == 0 {
		entries, err := os.ReadDir(*dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasSuffix(strings.ToLower(e.Name()), ".manifest.json") {
				continue
			}
			files = append(files, e.Name())
		}
	}

	var specs []release.ArtifactSpec
	var androidMeta *release.AndroidMeta
	for _, f := range files {
		if dockerArchiveFiles[filepath.Base(f)] {
			continue
		}
		full := f
		if !filepath.IsAbs(full) {
			full = filepath.Join(*dir, f)
		}
		spec, err := release.InferArtifactSpec(full)
		if err != nil {
			return err
		}
		specs = append(specs, spec)
		if spec.Kind == "apk" {
			info, err := parseAPKPath(full)
			if err != nil {
				return fmt.Errorf("verify signed apk %s: %w", spec.Filename, err)
			}
			if *minAndroidCode > 0 && info.VersionCode <= *minAndroidCode {
				return fmt.Errorf("android versionCode regression: got %d, must be > %d", info.VersionCode, *minAndroidCode)
			}
			androidMeta = &release.AndroidMeta{
				Package:           info.Package,
				VersionCode:       info.VersionCode,
				VersionName:       info.VersionName,
				SignatureChecksum: info.SignatureChecksum(),
			}
		}
	}
	for _, entry := range dockerRefs {
		specs = append(specs, release.ArtifactSpec{
			OS:       "linux",
			Arch:     "multi",
			Variant:  entry.Variant,
			Kind:     "docker",
			Filename: entry.Ref,
			Digest:   entry.Digest,
		})
		for _, arch := range entry.Archives {
			fname := filepath.Base(arch.File)
			size, sum, err := release.HashFile(filepath.Join(*dir, fname))
			if err != nil {
				return fmt.Errorf("hash docker archive %s: %w", fname, err)
			}
			specs = append(specs, release.ArtifactSpec{
				OS:        "linux",
				Arch:      arch.Arch,
				Variant:   entry.Variant,
				Kind:      "docker-archive",
				Filename:  fname,
				Digest:    arch.ImageID,
				SizeBytes: size,
				SHA256:    sum,
			})
		}
	}
	if len(specs) == 0 {
		return errors.New("no artifact files provided or found in -dir")
	}

	notesText := *notes
	if *notesFile != "" {
		raw, err := os.ReadFile(*notesFile)
		if err != nil {
			return fmt.Errorf("read -notes-file: %w", err)
		}
		notesText = string(raw)
	}
	notesText, err = release.PrepareNotes(notesText, *security)
	if err != nil {
		return err
	}

	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        *product,
		Version:        *version,
		Channel:        *channel,
		MinFromVersion: *minFrom,
		ReleasedAt:     ts,
		Notes:          notesText,
		Android:        androidMeta,
		Artifacts:      specs,
	}
	signed, err := release.SignManifest(m, *keyID, priv)
	if err != nil {
		return err
	}
	outBytes, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		return err
	}
	outBytes = append(outBytes, '\n')
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*outPath, outBytes, 0o644); err != nil {
		return err
	}
	fmt.Printf("SIGNED product=%s version=%s artifacts=%d key_id=%s\n", signed.Product, signed.Version, len(signed.Artifacts), *keyID)
	return nil
}

func parseAPKPath(path string) (apkinfo.Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return apkinfo.Info{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return apkinfo.Info{}, err
	}
	return apkinfo.Parse(f, st.Size())
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "path to signed manifest JSON")
	dir := fs.String("dir", "", "directory containing artifact files")
	pubSpec := fs.String("pub", "", "release public key spec (<key_id>:<b64>,...) or path to .pub file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *manifestPath == "" || *dir == "" {
		return errors.New("-manifest and -dir are required")
	}
	raw, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	var m release.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	spec := strings.TrimSpace(*pubSpec)
	if spec != "" {
		if st, serr := os.Stat(spec); serr == nil && !st.IsDir() {
			b, rerr := os.ReadFile(spec)
			if rerr != nil {
				return rerr
			}
			spec = strings.TrimSpace(string(b))
		}
	}
	kr, err := release.ResolveKeyRing(spec)
	if err != nil {
		return err
	}
	if err := release.VerifyManifest(m, kr); err != nil {
		return err
	}
	if err := release.VerifyArtifactsDir(m, *dir); err != nil {
		return err
	}
	fmt.Printf("VERIFIED product=%s version=%s artifacts=%d key_id=%s\n", m.Product, m.Version, len(m.Artifacts), m.Signature.KeyID)
	return nil
}

func runUpload(args []string) error {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	baseURL := fs.String("url", "", "License Server URL (e.g. http://127.0.0.1:18800)")
	token := fs.String("token", "", "Release upload Bearer token (cdxrel_...)")
	manifestPath := fs.String("manifest", "", "path to signed manifest JSON")
	dir := fs.String("dir", "", "directory containing artifact files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *baseURL == "" || *token == "" || *manifestPath == "" || *dir == "" {
		return errors.New("-url, -token, -manifest, and -dir are required")
	}
	rawManifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	var m release.Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return err
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	errCh := make(chan error, 1)
	go func() {
		defer pw.Close()
		part, err := mw.CreateFormFile("manifest", filepath.Base(*manifestPath))
		if err != nil {
			errCh <- err
			return
		}
		if _, err := io.Copy(part, bytes.NewReader(rawManifest)); err != nil {
			errCh <- err
			return
		}
		for _, a := range m.Artifacts {
			ap, err := mw.CreateFormFile("artifact", a.Filename)
			if err != nil {
				errCh <- err
				return
			}
			f, err := os.Open(filepath.Join(*dir, a.Filename))
			if err != nil {
				errCh <- err
				return
			}
			_, copyErr := io.Copy(ap, f)
			_ = f.Close()
			if copyErr != nil {
				errCh <- copyErr
				return
			}
		}
		errCh <- mw.Close()
	}()

	endpoint := strings.TrimRight(*baseURL, "/") + "/v1/releases"
	req, err := http.NewRequest(http.MethodPost, endpoint, pr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(*token))
	req.Header.Set("Content-Type", mw.FormDataContentType())

	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	writeErr := <-errCh
	if writeErr != nil {
		return writeErr
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upload failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	fmt.Printf("UPLOADED %s\n", strings.TrimSpace(string(body)))
	return nil
}
