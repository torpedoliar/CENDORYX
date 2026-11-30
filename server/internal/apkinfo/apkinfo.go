// Package apkinfo reads what the server needs from an uploaded APK (pilot plan Task 4): the
// manifest's package, versionCode and versionName, and the signing certificate from the APK
// Signing Block (scheme v3 or v2). The certificate's SHA-256, URL-safe base64 without
// padding, is the PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM Android's setup wizard checks
// before it installs the agent on a factory-reset device.
//
// The signature itself is not verified here: the setup wizard and the package installer do
// that on the device, and the uploader is an instance admin. What matters is that the
// checksum the QR carries is the one of the certificate in the file the server serves.
package apkinfo

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
)

// Signing block IDs (APK Signature Scheme v2, v3, v3.1).
const (
	blockV2  = 0x7109871a
	blockV3  = 0xf05368c0
	blockV31 = 0x1b93ad61
)

var (
	// ErrNotAPK is a file that is not a readable APK (no zip, no binary manifest).
	ErrNotAPK = errors.New("apkinfo: not an APK")
	// ErrUnsigned is an APK without a v2/v3 signature (unsigned, or signed with v1 only).
	ErrUnsigned = errors.New("apkinfo: the APK has no v2/v3 signature")
)

// Info is what the server records about one APK.
type Info struct {
	Package           string
	VersionCode       int64
	VersionName       string
	SigningCertSHA256 [32]byte
	// Scheme is 3 or 2: the signature scheme the certificate came from.
	Scheme int
}

// SignatureChecksum is the value for PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM.
func (i Info) SignatureChecksum() string {
	return base64.RawURLEncoding.EncodeToString(i.SigningCertSHA256[:])
}

// Parse reads an APK of size bytes from r.
func Parse(r io.ReaderAt, size int64) (Info, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
	}
	var manifest []byte
	for _, f := range zr.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
		}
		manifest, err = io.ReadAll(io.LimitReader(rc, 8<<20))
		_ = rc.Close()
		if err != nil {
			return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
		}
	}
	if manifest == nil {
		return Info{}, fmt.Errorf("%w: no AndroidManifest.xml", ErrNotAPK)
	}
	info, err := parseManifest(manifest)
	if err != nil {
		return Info{}, err
	}
	cert, scheme, err := signingCertificate(r, size)
	if err != nil {
		return Info{}, err
	}
	info.SigningCertSHA256 = sha256.Sum256(cert)
	info.Scheme = scheme
	return info, nil
}

// --- APK Signing Block --------------------------------------------------------------------

func signingCertificate(r io.ReaderAt, size int64) ([]byte, int, error) {
	// The End of Central Directory record is in the last 64 KiB + 22 bytes.
	tail := int64(65535 + 22)
	if tail > size {
		tail = size
	}
	if tail < 22 {
		return nil, 0, ErrNotAPK
	}
	buf := make([]byte, tail)
	if _, err := r.ReadAt(buf, size-tail); err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, fmt.Errorf("%w: %v", ErrNotAPK, err)
	}
	eocd := bytes.LastIndex(buf, []byte{0x50, 0x4b, 0x05, 0x06})
	if eocd < 0 || eocd+22 > len(buf) {
		return nil, 0, fmt.Errorf("%w: no end of central directory", ErrNotAPK)
	}
	cdOffset := int64(binary.LittleEndian.Uint32(buf[eocd+16:]))
	if cdOffset < 32 || cdOffset > size {
		return nil, 0, ErrUnsigned
	}
	footer := make([]byte, 24)
	if _, err := r.ReadAt(footer, cdOffset-24); err != nil {
		return nil, 0, ErrUnsigned
	}
	if string(footer[8:]) != "APK Sig Block 42" {
		return nil, 0, ErrUnsigned
	}
	blockSize := int64(binary.LittleEndian.Uint64(footer))
	start := cdOffset - blockSize - 8
	if blockSize < 24 || blockSize > 64<<20 || start < 0 {
		return nil, 0, fmt.Errorf("%w: damaged signing block", ErrNotAPK)
	}
	block := make([]byte, blockSize+8)
	if _, err := r.ReadAt(block, start); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrNotAPK, err)
	}
	if binary.LittleEndian.Uint64(block) != uint64(blockSize) {
		return nil, 0, fmt.Errorf("%w: signing block sizes disagree", ErrNotAPK)
	}
	pairs := block[8 : len(block)-24]
	values := map[uint32][]byte{}
	for len(pairs) > 0 {
		if len(pairs) < 12 {
			return nil, 0, fmt.Errorf("%w: damaged signing block", ErrNotAPK)
		}
		n := binary.LittleEndian.Uint64(pairs)
		if n < 4 || n > uint64(len(pairs)-8) {
			return nil, 0, fmt.Errorf("%w: damaged signing block", ErrNotAPK)
		}
		id := binary.LittleEndian.Uint32(pairs[8:])
		values[id] = pairs[12 : 8+n]
		pairs = pairs[8+n:]
	}
	// v3 first: with key rotation its certificate is the current signer.
	for _, s := range []struct {
		id     uint32
		scheme int
	}{{blockV31, 3}, {blockV3, 3}, {blockV2, 2}} {
		if v, ok := values[s.id]; ok {
			cert, err := firstCertificate(v)
			if err != nil {
				return nil, 0, err
			}
			return cert, s.scheme, nil
		}
	}
	return nil, 0, ErrUnsigned
}

// firstCertificate walks signers → signer → signed data → certificates → first. v2 and v3
// share that prefix.
func firstCertificate(v []byte) ([]byte, error) {
	bad := fmt.Errorf("%w: damaged signer", ErrNotAPK)
	signers, _, ok := readLP(v)
	if !ok {
		return nil, bad
	}
	signer, _, ok := readLP(signers)
	if !ok {
		return nil, bad
	}
	signedData, _, ok := readLP(signer)
	if !ok {
		return nil, bad
	}
	_, rest, ok := readLP(signedData) // digests
	if !ok {
		return nil, bad
	}
	certs, _, ok := readLP(rest)
	if !ok {
		return nil, bad
	}
	cert, _, ok := readLP(certs)
	if !ok || len(cert) == 0 {
		return nil, bad
	}
	return cert, nil
}

func readLP(b []byte) (value, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.LittleEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// --- binary AndroidManifest.xml -------------------------------------------------------------

const (
	resXML          = 0x0003
	resStringPool   = 0x0001
	resXMLResMap    = 0x0180
	resXMLStartElem = 0x0102

	attrVersionCode = 0x0101021b
	attrVersionName = 0x0101021c

	typeString = 0x03
	typeIntDec = 0x10
	typeIntHex = 0x11
)

func parseManifest(b []byte) (Info, error) {
	bad := func(why string) error { return fmt.Errorf("%w: manifest %s", ErrNotAPK, why) }
	if len(b) < 8 || binary.LittleEndian.Uint16(b) != resXML {
		return Info{}, bad("is not binary XML")
	}
	var strs []string
	var resMap []uint32
	off := int(binary.LittleEndian.Uint16(b[2:]))
	for off+8 <= len(b) {
		typ := binary.LittleEndian.Uint16(b[off:])
		hdr := int(binary.LittleEndian.Uint16(b[off+2:]))
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		if size < 8 || off+size > len(b) || hdr > size {
			return Info{}, bad("has a damaged chunk")
		}
		chunk := b[off : off+size]
		switch typ {
		case resStringPool:
			s, err := stringPool(chunk)
			if err != nil {
				return Info{}, bad(err.Error())
			}
			strs = s
		case resXMLResMap:
			for i := hdr; i+4 <= size; i += 4 {
				resMap = append(resMap, binary.LittleEndian.Uint32(chunk[i:]))
			}
		case resXMLStartElem:
			return manifestElement(chunk, hdr, strs, resMap)
		}
		off += size
	}
	return Info{}, bad("has no root element")
}

func manifestElement(chunk []byte, hdr int, strs []string, resMap []uint32) (Info, error) {
	bad := func(why string) error { return fmt.Errorf("%w: manifest %s", ErrNotAPK, why) }
	ext := chunk[hdr:]
	if len(ext) < 20 {
		return Info{}, bad("root element is damaged")
	}
	str := func(i uint32) string {
		if int(i) < len(strs) {
			return strs[i]
		}
		return ""
	}
	if str(binary.LittleEndian.Uint32(ext[4:])) != "manifest" {
		return Info{}, bad("root is not <manifest>")
	}
	attrStart := int(binary.LittleEndian.Uint16(ext[8:]))
	attrSize := int(binary.LittleEndian.Uint16(ext[10:]))
	count := int(binary.LittleEndian.Uint16(ext[12:]))
	if attrSize < 20 {
		return Info{}, bad("attributes are damaged")
	}
	var info Info
	for i := 0; i < count; i++ {
		a := attrStart + i*attrSize
		if a+20 > len(ext) {
			return Info{}, bad("attributes are damaged")
		}
		nameIdx := binary.LittleEndian.Uint32(ext[a+4:])
		raw := binary.LittleEndian.Uint32(ext[a+8:])
		dataType := ext[a+15]
		data := binary.LittleEndian.Uint32(ext[a+16:])
		name := str(nameIdx)
		var resID uint32
		if int(nameIdx) < len(resMap) {
			resID = resMap[nameIdx]
		}
		value := func() string {
			if raw != 0xffffffff {
				return str(raw)
			}
			if dataType == typeString {
				return str(data)
			}
			return ""
		}
		switch {
		case name == "package" && resID == 0:
			info.Package = value()
		case resID == attrVersionCode || (resID == 0 && name == "versionCode"):
			switch dataType {
			case typeIntDec, typeIntHex:
				info.VersionCode = int64(data)
			case typeString:
				var n int64
				if _, err := fmt.Sscan(value(), &n); err == nil {
					info.VersionCode = n
				}
			}
		case resID == attrVersionName || (resID == 0 && name == "versionName"):
			info.VersionName = value()
		}
	}
	if info.Package == "" || info.VersionCode < 1 {
		return Info{}, bad("has no package or versionCode")
	}
	return info, nil
}

func stringPool(c []byte) ([]string, error) {
	if len(c) < 28 {
		return nil, errors.New("string pool is damaged")
	}
	hdr := int(binary.LittleEndian.Uint16(c[2:]))
	count := int(binary.LittleEndian.Uint32(c[8:]))
	utf8 := binary.LittleEndian.Uint32(c[16:])&(1<<8) != 0
	start := int(binary.LittleEndian.Uint32(c[20:]))
	if count > 1<<20 || hdr+4*count > len(c) || start > len(c) {
		return nil, errors.New("string pool is damaged")
	}
	out := make([]string, count)
	// Charge decoded work against the bytes the manifest already carries. Offsets are
	// only upper-bound checked, so many entries may alias one long string; without this
	// budget the work grows with entries times string length while the input grows four
	// bytes per entry. One UTF-16 unit can become at most three UTF-8 bytes.
	decoded := 0
	for i := 0; i < count; i++ {
		o := start + int(binary.LittleEndian.Uint32(c[hdr+4*i:]))
		if o < start || o >= len(c) {
			return nil, errors.New("string pool is damaged")
		}
		s, size, ok := decodeString(c[o:], utf8)
		if !ok {
			return nil, errors.New("string pool is damaged")
		}
		decoded += size
		if decoded > 4*len(c) {
			return nil, errors.New("string pool expands beyond the accepted bytes")
		}
		out[i] = s
	}
	return out, nil
}

// decodeString returns the decoded string and how many units of decoded content it carries
// (UTF-16 code units, or UTF-8 bytes), so a caller can charge the work against a budget.
func decodeString(b []byte, utf8 bool) (string, int, bool) {
	if utf8 {
		// UTF-16 length, then UTF-8 byte length, each 1 or 2 bytes.
		_, n1, ok := utf8Len(b)
		if !ok {
			return "", 0, false
		}
		size, n2, ok := utf8Len(b[n1:])
		if !ok || n1+n2+size > len(b) {
			return "", 0, false
		}
		return string(b[n1+n2 : n1+n2+size]), size, true
	}
	if len(b) < 2 {
		return "", 0, false
	}
	n := int(binary.LittleEndian.Uint16(b))
	p := 2
	if n&0x8000 != 0 {
		if len(b) < 4 {
			return "", 0, false
		}
		n = (n&0x7fff)<<16 | int(binary.LittleEndian.Uint16(b[2:]))
		p = 4
	}
	if p+2*n > len(b) {
		return "", 0, false
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[p+2*i:])
	}
	return string(utf16.Decode(u)), n, true
}

func utf8Len(b []byte) (int, int, bool) {
	if len(b) < 1 {
		return 0, 0, false
	}
	if b[0]&0x80 == 0 {
		return int(b[0]), 1, true
	}
	if len(b) < 2 {
		return 0, 0, false
	}
	return int(b[0]&0x7f)<<8 | int(b[1]), 2, true
}
