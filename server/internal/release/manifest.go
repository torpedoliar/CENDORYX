// Package release defines signed Cendoryx release manifests and artifact verification
// (pilot plan Task 15). Both the release pipeline CLI (cmd/release) and License Server
// share this canonical format and Ed25519 verification logic.
package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

const (
	FormatVersion = 1

	ProductCendoryx      = "cendoryx"
	ProductLicenseServer = "cendoryx-license-server"

	ChannelPilot  = "pilot"
	ChannelStable = "stable"

	SigAlgEd25519 = "Ed25519"
)

// EmbeddedReleaseKeys holds trusted Ed25519 public keys injected at build time via
// -ldflags ("-X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=r1:b64,...").
var EmbeddedReleaseKeys = ""

var (
	ErrNoReleaseKey     = errors.New("release: no trusted release public keys configured")
	ErrUnknownKey       = errors.New("release: unknown signing key_id")
	ErrInvalidSignature = errors.New("release: invalid manifest signature")
	ErrInvalidManifest  = errors.New("release: invalid manifest")
	ErrArtifactMismatch = errors.New("release: artifact verification failed")
)

type AndroidMeta struct {
	Package           string `json:"package"`
	VersionCode       int64  `json:"version_code"`
	VersionName       string `json:"version_name"`
	SignatureChecksum string `json:"signature_checksum"`
}

type ArtifactSpec struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Variant   string `json:"variant,omitempty"`
	Kind      string `json:"kind"`
	Filename  string `json:"filename"`
	Digest    string `json:"digest,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

type SignatureBlock struct {
	KeyID string `json:"key_id"`
	Alg   string `json:"alg"`
	Value string `json:"value"`
}

type Manifest struct {
	FormatVersion  int             `json:"format_version"`
	Product        string          `json:"product"`
	Version        string          `json:"version"`
	Channel        string          `json:"channel"`
	MinFromVersion string          `json:"min_from_version,omitempty"`
	ReleasedAt     string          `json:"released_at"`
	Notes          string          `json:"notes,omitempty"`
	Android        *AndroidMeta    `json:"android,omitempty"`
	Artifacts      []ArtifactSpec  `json:"artifacts"`
	Signature      *SignatureBlock `json:"signature,omitempty"`
}

// ResolveKeyRing returns the dev/config override keyring when non-empty, otherwise EmbeddedReleaseKeys.
func ResolveKeyRing(override string) (license.KeyRing, error) {
	if strings.TrimSpace(override) != "" {
		return license.ParseKeyRing(override)
	}
	return license.ParseKeyRing(EmbeddedReleaseKeys)
}

// GenerateSigningKeyPair creates a fresh Ed25519 keypair for release manifest signing.
func GenerateSigningKeyPair(keyID string) (ed25519.PrivateKey, string, error) {
	if strings.TrimSpace(keyID) == "" {
		return nil, "", errors.New("key_id is required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	pubEntry := keyID + ":" + base64.StdEncoding.EncodeToString(pub)
	if _, err := license.ParseKeyRing(pubEntry); err != nil {
		return nil, "", err
	}
	return priv, pubEntry, nil
}

// ParsePrivateKeySeed parses a base64-encoded 32-byte Ed25519 seed (or 64-byte private key).
func ParsePrivateKey(raw string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty release private key")
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode release private key: %w", err)
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	default:
		return nil, fmt.Errorf("unexpected Ed25519 private key length %d", len(b))
	}
}

// EncodePrivateKey encodes the Ed25519 32-byte seed as base64.
func EncodePrivateKey(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Seed())
}

func ValidProduct(p string) bool {
	return p == ProductCendoryx || p == ProductLicenseServer
}

func ValidChannel(c string) bool {
	return c == ChannelPilot || c == ChannelStable
}

func SafeFilename(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

var strictSemverRe = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// ValidSemver reports whether v is a strict SemVer 2.0.0 string (optional leading "v")
// without path traversal or whitespace characters.
func ValidSemver(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	if strings.Contains(v, "..") || strings.ContainsAny(v, `/\ `+"\t\r\n") {
		return false
	}
	return strictSemverRe.MatchString(v)
}

func canonicalCopy(m Manifest) (Manifest, []byte, error) {
	if m.FormatVersion != FormatVersion {
		return Manifest{}, nil, fmt.Errorf("%w: unsupported format_version %d", ErrInvalidManifest, m.FormatVersion)
	}
	m.Product = strings.TrimSpace(m.Product)
	if !ValidProduct(m.Product) {
		return Manifest{}, nil, fmt.Errorf("%w: unsupported product %q", ErrInvalidManifest, m.Product)
	}
	if !ValidSemver(m.Version) {
		return Manifest{}, nil, fmt.Errorf("%w: version %q must be strict SemVer 2.0.0 without path traversal or whitespace", ErrInvalidManifest, m.Version)
	}
	if m.MinFromVersion != "" && !ValidSemver(m.MinFromVersion) {
		return Manifest{}, nil, fmt.Errorf("%w: min_from_version %q must be strict SemVer 2.0.0", ErrInvalidManifest, m.MinFromVersion)
	}
	if len(m.Notes) > 8192 {
		return Manifest{}, nil, fmt.Errorf("%w: release notes must be <= 8192 chars", ErrInvalidManifest)
	}
	m.Channel = strings.TrimSpace(m.Channel)
	if !ValidChannel(m.Channel) {
		return Manifest{}, nil, fmt.Errorf("%w: channel must be pilot or stable", ErrInvalidManifest)
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(m.ReleasedAt)); err != nil {
		return Manifest{}, nil, fmt.Errorf("%w: released_at must be RFC3339", ErrInvalidManifest)
	}
	if len(m.Artifacts) == 0 {
		return Manifest{}, nil, fmt.Errorf("%w: at least one artifact is required", ErrInvalidManifest)
	}
	arts := make([]ArtifactSpec, len(m.Artifacts))
	seenFiles := make(map[string]struct{}, len(m.Artifacts))
	for i, a := range m.Artifacts {
		if a.Kind == "docker" {
			if !validDockerRef(a.Filename) || !validSha256Digest(a.Digest) {
				return Manifest{}, nil, fmt.Errorf("%w: docker artifact %q requires valid sha256:<64hex> digest", ErrInvalidManifest, a.Filename)
			}
			a.SHA256 = strings.ToLower(strings.TrimPrefix(a.Digest, "sha256:"))
			if a.SizeBytes < 0 {
				return Manifest{}, nil, fmt.Errorf("%w: artifact %s size_bytes cannot be negative", ErrInvalidManifest, a.Filename)
			}
		} else {
			if !SafeFilename(a.Filename) {
				return Manifest{}, nil, fmt.Errorf("%w: unsafe artifact filename %q", ErrInvalidManifest, a.Filename)
			}
			a.SHA256 = strings.ToLower(strings.TrimSpace(a.SHA256))
			if len(a.SHA256) != 64 {
				return Manifest{}, nil, fmt.Errorf("%w: artifact %s sha256 must be 64 hex chars", ErrInvalidManifest, a.Filename)
			}
			if _, err := hex.DecodeString(a.SHA256); err != nil {
				return Manifest{}, nil, fmt.Errorf("%w: artifact %s sha256 invalid hex", ErrInvalidManifest, a.Filename)
			}
			if a.SizeBytes <= 0 {
				return Manifest{}, nil, fmt.Errorf("%w: artifact %s size_bytes must be positive", ErrInvalidManifest, a.Filename)
			}
			if a.Kind == "docker-archive" {
				a.Digest = strings.ToLower(strings.TrimSpace(a.Digest))
				if !validSha256Digest(a.Digest) {
					return Manifest{}, nil, fmt.Errorf("%w: docker-archive artifact %q requires valid sha256:<64hex> digest", ErrInvalidManifest, a.Filename)
				}
			}
		}
		if _, dup := seenFiles[a.Filename]; dup {
			return Manifest{}, nil, fmt.Errorf("%w: duplicate artifact filename %q", ErrInvalidManifest, a.Filename)
		}
		seenFiles[a.Filename] = struct{}{}
		if strings.TrimSpace(a.OS) == "" || strings.TrimSpace(a.Arch) == "" || strings.TrimSpace(a.Kind) == "" {
			return Manifest{}, nil, fmt.Errorf("%w: artifact %s requires os, arch, and kind", ErrInvalidManifest, a.Filename)
		}
		arts[i] = a
	}
	sort.Slice(arts, func(i, j int) bool {
		if arts[i].Filename != arts[j].Filename {
			return arts[i].Filename < arts[j].Filename
		}
		if arts[i].OS != arts[j].OS {
			return arts[i].OS < arts[j].OS
		}
		return arts[i].Arch < arts[j].Arch
	})
	if m.Android != nil {
		if strings.TrimSpace(m.Android.Package) == "" || m.Android.VersionCode <= 0 || strings.TrimSpace(m.Android.SignatureChecksum) == "" {
			return Manifest{}, nil, fmt.Errorf("%w: android metadata requires package, version_code > 0, and signature_checksum", ErrInvalidManifest)
		}
	}
	unsigned := m
	unsigned.Artifacts = arts
	unsigned.Signature = nil
	payload, err := json.Marshal(unsigned)
	if err != nil {
		return Manifest{}, nil, fmt.Errorf("marshal canonical manifest: %w", err)
	}
	return unsigned, payload, nil
}

// ValidateManifest validates structural and artifact constraints without checking signature or files.
func ValidateManifest(m Manifest) error {
	_, _, err := canonicalCopy(m)
	return err
}

// SignManifest normalizes, validates, and signs a release manifest with Ed25519.
func SignManifest(m Manifest, keyID string, priv ed25519.PrivateKey) (Manifest, error) {
	if strings.TrimSpace(keyID) == "" || len(priv) != ed25519.PrivateKeySize {
		return Manifest{}, errors.New("release: valid key_id and Ed25519 private key are required")
	}
	unsigned, payload, err := canonicalCopy(m)
	if err != nil {
		return Manifest{}, err
	}
	sig := ed25519.Sign(priv, payload)
	unsigned.Signature = &SignatureBlock{
		KeyID: keyID,
		Alg:   SigAlgEd25519,
		Value: base64.StdEncoding.EncodeToString(sig),
	}
	return unsigned, nil
}

// VerifyManifest validates structure and verifies the Ed25519 signature against kr.
func VerifyManifest(m Manifest, kr license.KeyRing) error {
	if kr.Len() == 0 {
		return ErrNoReleaseKey
	}
	if m.Signature == nil {
		return ErrInvalidSignature
	}
	if m.Signature.Alg != SigAlgEd25519 || strings.TrimSpace(m.Signature.KeyID) == "" {
		return ErrInvalidSignature
	}
	pub, ok := kr.Lookup(m.Signature.KeyID)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKey, m.Signature.KeyID)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature.Value))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	_, payload, err := canonicalCopy(m)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, payload, sigBytes) {
		return ErrInvalidSignature
	}
	return nil
}

// VerifyArtifactsDir verifies every artifact listed in m exists in dir, matches SizeBytes and
// SHA256, and (for APKs) matches the manifest's AndroidMeta via apkinfo.Parse.
func VerifyArtifactsDir(m Manifest, dir string) error {
	if _, _, err := canonicalCopy(m); err != nil {
		return err
	}
	hasAPK := false
	for _, a := range m.Artifacts {
		if a.Kind == "docker" {
			continue
		}
		p := filepath.Join(dir, a.Filename)
		if err := VerifyArtifactFile(a, p, m.Android); err != nil {
			return err
		}
		if a.Kind == "apk" {
			hasAPK = true
		}
	}
	if m.Android != nil && !hasAPK {
		return fmt.Errorf("%w: android metadata present without any apk artifact", ErrArtifactMismatch)
	}
	return nil
}

// VerifyArtifactFile verifies one artifact file's size, SHA-256, and optional APK manifest/signature.
func VerifyArtifactFile(spec ArtifactSpec, path string, androidMeta *AndroidMeta) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: open %s: %v", ErrArtifactMismatch, spec.Filename, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("%w: stat %s: %v", ErrArtifactMismatch, spec.Filename, err)
	}
	if st.Size() != spec.SizeBytes {
		return fmt.Errorf("%w: %s size=%d want=%d", ErrArtifactMismatch, spec.Filename, st.Size(), spec.SizeBytes)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("%w: hash %s: %v", ErrArtifactMismatch, spec.Filename, err)
	}
	gotSum := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotSum, spec.SHA256) {
		return fmt.Errorf("%w: %s sha256=%s want=%s", ErrArtifactMismatch, spec.Filename, gotSum, spec.SHA256)
	}
	if spec.Kind == "apk" && androidMeta != nil {
		info, err := apkinfo.Parse(f, st.Size())
		if err != nil {
			return fmt.Errorf("%w: parse apk %s: %v", ErrArtifactMismatch, spec.Filename, err)
		}
		if info.Package != androidMeta.Package ||
			info.VersionCode != androidMeta.VersionCode ||
			(androidMeta.VersionName != "" && info.VersionName != androidMeta.VersionName) ||
			info.SignatureChecksum() != androidMeta.SignatureChecksum {
			return fmt.Errorf("%w: apk metadata mismatch (apk={%s,%d,%s,%s} manifest={%s,%d,%s,%s})",
				ErrArtifactMismatch,
				info.Package, info.VersionCode, info.VersionName, info.SignatureChecksum(),
				androidMeta.Package, androidMeta.VersionCode, androidMeta.VersionName, androidMeta.SignatureChecksum)
		}
	}
	return nil
}

// HashFile computes the byte length and lowercase hex SHA-256 of a file.
func HashFile(path string) (size int64, shaHex string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// InferArtifactSpec fills OS, Arch, Variant, Kind from standard Cendoryx release filenames.
func InferArtifactSpec(path string) (ArtifactSpec, error) {
	name := filepath.Base(path)
	if !SafeFilename(name) {
		return ArtifactSpec{}, fmt.Errorf("unsafe artifact filename %q", name)
	}
	size, sum, err := HashFile(path)
	if err != nil {
		return ArtifactSpec{}, err
	}
	spec := ArtifactSpec{
		Filename:  name,
		SizeBytes: size,
		SHA256:    sum,
	}
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".apk"):
		spec.OS = "android"
		spec.Arch = "universal"
		spec.Variant = "release"
		spec.Kind = "apk"
	case strings.HasSuffix(lower, ".msi"):
		spec.OS = "windows"
		spec.Arch = "amd64"
		spec.Variant = "all-in-one"
		spec.Kind = "msi"
	case strings.HasPrefix(lower, "cendoryx-docker-") && strings.HasSuffix(lower, ".tar.gz"):
		spec.OS = "linux"
		spec.Kind = "docker-archive"
		body := strings.TrimSuffix(strings.TrimPrefix(lower, "cendoryx-docker-"), ".tar.gz")
		if svcVer, arch, ok := strings.Cut(body, "-linux-"); ok {
			spec.Arch = arch
			for i := 0; i+1 < len(svcVer); i++ {
				if svcVer[i] == '-' && svcVer[i+1] >= '0' && svcVer[i+1] <= '9' {
					spec.Variant = svcVer[:i]
					break
				}
			}
			if spec.Variant == "" {
				spec.Variant = svcVer
			}
		} else {
			spec.Arch = "amd64"
		}
	case strings.HasSuffix(lower, ".tar.gz"):
		spec.OS = "linux"
		spec.Kind = "tar.gz"
		switch {
		case strings.Contains(lower, "-arm64"):
			spec.Arch = "arm64"
		default:
			spec.Arch = "amd64"
		}
		switch {
		case strings.Contains(lower, "-offline"):
			spec.Variant = "offline"
		case strings.Contains(lower, "-online"):
			spec.Variant = "online"
		}
	default:
		return ArtifactSpec{}, fmt.Errorf("unrecognized artifact extension for %q", name)
	}
	return spec, nil
}

// ParseSemver parses strict SemVer 2.0.0 (major.minor.patch with optional -prerelease
// and +build metadata). Returned suffix contains only -prerelease because +build
// metadata does not affect version ordering.
func ParseSemver(v string) (major, minor, patch int, suffix string, ok bool) {
	v = strings.TrimSpace(v)
	if !ValidSemver(v) {
		return 0, 0, 0, "", false
	}
	v = strings.TrimPrefix(v, "v")
	if plusIdx := strings.IndexByte(v, '+'); plusIdx >= 0 {
		v = v[:plusIdx]
	}
	core := v
	if dashIdx := strings.IndexByte(v, '-'); dashIdx >= 0 {
		core = v[:dashIdx]
		suffix = v[dashIdx:]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return 0, 0, 0, "", false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return 0, 0, 0, "", false
	}
	return maj, min, pat, suffix, true
}
