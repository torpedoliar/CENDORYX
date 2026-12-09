package release

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

var (
	ErrMinVersionNotMet   = errors.New("release: current version is below min_from_version")
	ErrNotNewer           = errors.New("release: target version is not newer than current version")
	ErrMaintenanceExpired = errors.New("release: license maintenance window does not cover this release")
)

func validDockerRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return ref != "" && !strings.Contains(ref, "..") && !strings.ContainsAny(ref, "\r\n\t ") && strings.Contains(ref, "@sha256:")
}

func validSha256Digest(d string) bool {
	if !strings.HasPrefix(d, "sha256:") {
		return false
	}
	hx := strings.TrimPrefix(d, "sha256:")
	if len(hx) != 64 {
		return false
	}
	_, err := hex.DecodeString(hx)
	return err == nil
}

// CompareSemver compares two major.minor.patch versions (with optional -prerelease suffix).
// Returns (cmp, true) where cmp is -1, 0, or 1; returns (0, false) if either is unparseable.
func CompareSemver(a, b string) (int, bool) {
	majA, minA, patA, sufA, okA := ParseSemver(a)
	majB, minB, patB, sufB, okB := ParseSemver(b)
	if !okA || !okB {
		return 0, false
	}
	if majA != majB {
		if majA < majB {
			return -1, true
		}
		return 1, true
	}
	if minA != minB {
		if minA < minB {
			return -1, true
		}
		return 1, true
	}
	if patA != patB {
		if patA < patB {
			return -1, true
		}
		return 1, true
	}
	// Release without suffix beats prerelease (-dev, -rc.1); +build metadata is ignored.
	if sufA == sufB {
		return 0, true
	}
	if sufA == "" {
		return 1, true
	}
	if sufB == "" {
		return -1, true
	}
	return comparePrerelease(strings.TrimPrefix(sufA, "-"), strings.TrimPrefix(sufB, "-")), true
}

func comparePrerelease(a, b string) int {
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	for i := 0; i < len(partsA) && i < len(partsB); i++ {
		pa, pb := partsA[i], partsB[i]
		if pa == pb {
			continue
		}
		numA, numB := isDigitsOnly(pa), isDigitsOnly(pb)
		switch {
		case numA && numB:
			if len(pa) != len(pb) {
				if len(pa) < len(pb) {
					return -1
				}
				return 1
			}
			if pa < pb {
				return -1
			}
			return 1
		case numA:
			return -1
		case numB:
			return 1
		default:
			if pa < pb {
				return -1
			}
			return 1
		}
	}
	if len(partsA) < len(partsB) {
		return -1
	}
	if len(partsA) > len(partsB) {
		return 1
	}
	return 0
}

func isDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CheckEntitlement enforces version monotonicity, min_from_version, and license entitlement
// (perpetual maintenance_until or subscription expiry). Passing lic == nil skips license checks.
func CheckEntitlement(m Manifest, currentVersion string, lic *license.Payload, now time.Time) error {
	cur := strings.TrimSpace(currentVersion)
	if cur != "" && cur != "dev" {
		if cmp, ok := CompareSemver(m.Version, cur); ok && cmp <= 0 {
			return fmt.Errorf("%w: target=%s current=%s", ErrNotNewer, m.Version, cur)
		}
		if strings.TrimSpace(m.MinFromVersion) != "" {
			if cmp, ok := CompareSemver(cur, m.MinFromVersion); ok && cmp < 0 {
				return fmt.Errorf("%w: current=%s min_from_version=%s", ErrMinVersionNotMet, cur, m.MinFromVersion)
			}
		}
	}
	if lic != nil {
		state := lic.Evaluate(now, true)
		if state == license.StateExpired || state == license.StateNone {
			return fmt.Errorf("%w: license is %v", ErrMaintenanceExpired, state)
		}
		if lic.Term == "perpetual" && lic.MaintenanceUntil != nil {
			relAt, err := time.Parse(time.RFC3339, strings.TrimSpace(m.ReleasedAt))
			if err != nil {
				return fmt.Errorf("%w: invalid released_at", ErrInvalidManifest)
			}
			if relAt.After(*lic.MaintenanceUntil) {
				return fmt.Errorf("%w: released_at=%s exceeds maintenance_until=%s",
					ErrMaintenanceExpired, relAt.UTC().Format(time.RFC3339), lic.MaintenanceUntil.UTC().Format(time.RFC3339))
			}
		}
	}
	return nil
}

// FilterEntitledManifests returns only manifests eligible for installation under currentVersion + lic.
func FilterEntitledManifests(list []Manifest, currentVersion string, lic *license.Payload, now time.Time) []Manifest {
	out := make([]Manifest, 0, len(list))
	for _, m := range list {
		if CheckEntitlement(m, currentVersion, lic, now) == nil {
			out = append(out, m)
		}
	}
	return out
}

// VerifyAndExtractBundle extracts an offline update archive (.zip, .tar.gz, .tgz) containing
// manifest.json and artifacts into dstDir, verifying the Ed25519 signature and SHA-256 of
// every extracted artifact.
func VerifyAndExtractBundle(r io.ReaderAt, size int64, filename, dstDir string, kr license.KeyRing) (Manifest, error) {
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		return Manifest{}, err
	}
	lower := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.HasSuffix(lower, ".zip"):
		if err := extractZipBundle(r, size, dstDir); err != nil {
			return Manifest{}, err
		}
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		sr := io.NewSectionReader(r, 0, size)
		if err := extractTarGzBundle(sr, dstDir); err != nil {
			return Manifest{}, err
		}
	default:
		return Manifest{}, fmt.Errorf("%w: bundle must be .zip or .tar.gz", ErrInvalidManifest)
	}

	rawManifest, err := os.ReadFile(filepath.Join(dstDir, "manifest.json"))
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: manifest.json missing from bundle", ErrInvalidManifest)
	}
	var m Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: malformed manifest.json: %v", ErrInvalidManifest, err)
	}
	if err := VerifyManifest(m, kr); err != nil {
		return Manifest{}, err
	}
	if err := verifyPresentBundleArtifacts(m, dstDir); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func verifyPresentBundleArtifacts(m Manifest, dir string) error {
	if _, _, err := canonicalCopy(m); err != nil {
		return err
	}
	specByName := make(map[string]ArtifactSpec, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if a.Kind != "docker" {
			specByName[a.Filename] = a
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	verifiedCount := 0
	for _, e := range entries {
		if e.IsDir() || e.Name() == "manifest.json" {
			continue
		}
		spec, ok := specByName[e.Name()]
		if !ok {
			return fmt.Errorf("%w: unexpected unmanifested file %q in bundle", ErrArtifactMismatch, e.Name())
		}
		if err := VerifyArtifactFile(spec, filepath.Join(dir, e.Name()), m.Android); err != nil {
			return err
		}
		verifiedCount++
	}
	if verifiedCount == 0 {
		// Allow docker-only manifests to pass when manifest has docker artifacts.
		hasDocker := false
		for _, a := range m.Artifacts {
			if a.Kind == "docker" {
				hasDocker = true
				break
			}
		}
		if !hasDocker {
			return fmt.Errorf("%w: bundle contains no verified artifacts", ErrArtifactMismatch)
		}
	}
	return nil
}

func bundleDestName(entryName string) (string, error) {
	clean := strings.TrimPrefix(strings.ReplaceAll(entryName, `\`, "/"), "./")
	clean = strings.TrimSuffix(clean, "/")
	if clean == "" || strings.Contains(clean, "..") {
		return "", fmt.Errorf("%w: unsafe archive path %q", ErrArtifactMismatch, entryName)
	}
	base := filepath.Base(clean)
	if !SafeFilename(base) {
		return "", fmt.Errorf("%w: unsafe archive entry %q", ErrArtifactMismatch, entryName)
	}
	return base, nil
}

func extractZipBundle(r io.ReaderAt, size int64, dstDir string) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("%w: open zip: %v", ErrInvalidManifest, err)
	}
	const maxTotal = int64(2) << 30
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlinks disallowed in bundle", ErrArtifactMismatch)
		}
		name, err := bundleDestName(f.Name)
		if err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, name)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			_ = rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxTotal-total+1))
		total += n
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil || total > maxTotal {
			return fmt.Errorf("%w: extract zip entry %s failed", ErrArtifactMismatch, name)
		}
	}
	return nil
}

func extractTarGzBundle(r io.Reader, dstDir string) error {
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("%w: open gzip: %v", ErrInvalidManifest, err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)
	const maxTotal = int64(2) << 30
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: read tar: %v", ErrInvalidManifest, err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("%w: unsupported non-regular tar entry %q", ErrArtifactMismatch, hdr.Name)
		}
		name, err := bundleDestName(hdr.Name)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, name)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, maxTotal-total+1))
		total += n
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil || total > maxTotal {
			return fmt.Errorf("%w: extract tar entry %s failed", ErrArtifactMismatch, name)
		}
	}
	return nil
}
