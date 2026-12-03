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
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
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
	Package             string
	VersionCode         int64
	VersionName         string
	MinSDK              *int
	TargetSDK           *int
	SupportedABIs       []string
	HasLauncherActivity bool
	SigningCertSHA256   [32]byte
	// Scheme is 3 or 2: the signature scheme the certificate came from.
	Scheme int
}

// SigningChecksum is the value for PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM.
func (i Info) SignatureChecksum() string {
	return base64.RawURLEncoding.EncodeToString(i.SigningCertSHA256[:])
}

// SigningCertSHA256Hex returns the lowercase hex digest of the primary signing certificate.
func (i Info) SigningCertSHA256Hex() string {
	return hex.EncodeToString(i.SigningCertSHA256[:])
}

// Parse reads an APK of size bytes from r.
func Parse(r io.ReaderAt, size int64) (Info, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
	}
	var manifest []byte
	abiSet := make(map[string]struct{})
	for _, f := range zr.File {
		if f.Name == "AndroidManifest.xml" {
			rc, err := f.Open()
			if err != nil {
				return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
			}
			manifest, err = io.ReadAll(io.LimitReader(rc, 8<<20))
			_ = rc.Close()
			if err != nil {
				return Info{}, fmt.Errorf("%w: %v", ErrNotAPK, err)
			}
			continue
		}
		if abi, ok := parseZipABI(f.Name); ok {
			abiSet[abi] = struct{}{}
		}
	}
	if manifest == nil {
		return Info{}, fmt.Errorf("%w: no AndroidManifest.xml", ErrNotAPK)
	}
	info, err := parseManifest(manifest)
	if err != nil {
		return Info{}, err
	}
	if len(abiSet) > 0 {
		abis := make([]string, 0, len(abiSet))
		for abi := range abiSet {
			abis = append(abis, abi)
		}
		sort.Strings(abis)
		if len(abis) > 16 {
			abis = abis[:16]
		}
		info.SupportedABIs = abis
	}
	cert, scheme, err := signingCertificate(r, size)
	if err != nil {
		return Info{}, err
	}
	info.SigningCertSHA256 = sha256.Sum256(cert)
	info.Scheme = scheme
	return info, nil
}

func parseZipABI(entryName string) (string, bool) {
	if !strings.HasPrefix(entryName, "lib/") {
		return "", false
	}
	rest := strings.TrimPrefix(entryName, "lib/")
	abi, file, ok := strings.Cut(rest, "/")
	if !ok || abi == "" || file == "" || strings.Contains(file, "/") {
		return "", false
	}
	if len(abi) > 32 {
		return "", false
	}
	for _, ch := range abi {
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			return "", false
		}
	}
	return abi, true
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
	resXMLEndElem   = 0x0103

	attrName             = 0x01010003
	attrEnabled          = 0x0101000e
	attrExported         = 0x01010010
	attrMinSdkVersion    = 0x0101020c
	attrVersionCode      = 0x0101021b
	attrVersionName      = 0x0101021c
	attrTargetSdkVersion = 0x01010270

	typeString  = 0x03
	typeIntDec  = 0x10
	typeIntHex  = 0x11
	typeIntBool = 0x12
)

type manifestAttr struct {
	name     string
	resID    uint32
	dataType uint8
	data     uint32
	strVal   string
}

func parseStartElem(chunk []byte, hdr int, strs []string, resMap []uint32) (elemName string, attrs []manifestAttr, err error) {
	ext := chunk[hdr:]
	if len(ext) < 20 {
		return "", nil, fmt.Errorf("element is damaged")
	}
	str := func(i uint32) string {
		if int(i) < len(strs) {
			return strs[i]
		}
		return ""
	}
	elemName = str(binary.LittleEndian.Uint32(ext[4:]))
	attrStart := int(binary.LittleEndian.Uint16(ext[8:]))
	attrSize := int(binary.LittleEndian.Uint16(ext[10:]))
	count := int(binary.LittleEndian.Uint16(ext[12:]))
	if attrSize < 20 {
		return "", nil, fmt.Errorf("attributes are damaged")
	}
	attrs = make([]manifestAttr, 0, count)
	for i := 0; i < count; i++ {
		a := attrStart + i*attrSize
		if a+20 > len(ext) {
			return "", nil, fmt.Errorf("attributes are damaged")
		}
		nameIdx := binary.LittleEndian.Uint32(ext[a+4:])
		raw := binary.LittleEndian.Uint32(ext[a+8:])
		dataType := ext[a+15]
		data := binary.LittleEndian.Uint32(ext[a+16:])
		var resID uint32
		if int(nameIdx) < len(resMap) {
			resID = resMap[nameIdx]
		}
		var strVal string
		if raw != 0xffffffff {
			strVal = str(raw)
		} else if dataType == typeString {
			strVal = str(data)
		}
		attrs = append(attrs, manifestAttr{
			name:     str(nameIdx),
			resID:    resID,
			dataType: dataType,
			data:     data,
			strVal:   strVal,
		})
	}
	return elemName, attrs, nil
}

func parseEndElemName(chunk []byte, hdr int, strs []string) (string, error) {
	ext := chunk[hdr:]
	if len(ext) < 8 {
		return "", fmt.Errorf("end element is damaged")
	}
	idx := binary.LittleEndian.Uint32(ext[4:])
	if int(idx) < len(strs) {
		return strs[idx], nil
	}
	return "", nil
}

func attrInt(a manifestAttr) (int, bool) {
	switch a.dataType {
	case typeIntDec, typeIntHex:
		return int(int32(a.data)), true
	case typeString:
		n, err := strconv.Atoi(strings.TrimSpace(a.strVal))
		if err == nil {
			return n, true
		}
	}
	return 0, false
}

func attrBool(a manifestAttr) (bool, bool) {
	if a.dataType == typeIntBool || a.dataType == typeIntDec || a.dataType == typeIntHex {
		return a.data != 0, true
	}
	if a.dataType == typeString {
		switch strings.ToLower(strings.TrimSpace(a.strVal)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func parseManifest(b []byte) (Info, error) {
	bad := func(why string) error { return fmt.Errorf("%w: manifest %s", ErrNotAPK, why) }
	if len(b) < 8 || binary.LittleEndian.Uint16(b) != resXML {
		return Info{}, bad("is not binary XML")
	}
	var strs []string
	var resMap []uint32
	var info Info
	var sawRoot bool
	var stack []string
	appEnabled := true
	actEnabled := true
	actExported := true
	inIntentFilter := false
	filterHasMain := false
	filterHasLauncher := false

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
			elemName, attrs, err := parseStartElem(chunk, hdr, strs, resMap)
			if err != nil {
				return Info{}, bad(err.Error())
			}
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if !sawRoot {
				sawRoot = true
				if elemName != "manifest" {
					return Info{}, bad("root is not <manifest>")
				}
				for _, a := range attrs {
					switch {
					case a.name == "package" && a.resID == 0:
						info.Package = a.strVal
					case a.resID == attrVersionCode || (a.resID == 0 && a.name == "versionCode"):
						switch a.dataType {
						case typeIntDec, typeIntHex:
							info.VersionCode = int64(a.data)
						case typeString:
							var n int64
							if _, err := fmt.Sscan(a.strVal, &n); err == nil {
								info.VersionCode = n
							}
						}
					case a.resID == attrVersionName || (a.resID == 0 && a.name == "versionName"):
						info.VersionName = a.strVal
					}
				}
				if info.Package == "" || info.VersionCode < 1 {
					return Info{}, bad("has no package or versionCode")
				}
			} else {
				switch {
				case elemName == "uses-sdk" && parent == "manifest":
					for _, a := range attrs {
						switch {
						case a.resID == attrMinSdkVersion || (a.resID == 0 && a.name == "minSdkVersion"):
							if v, ok := attrInt(a); ok && v >= 1 && v <= 100 {
								val := v
								info.MinSDK = &val
							}
						case a.resID == attrTargetSdkVersion || (a.resID == 0 && a.name == "targetSdkVersion"):
							if v, ok := attrInt(a); ok && v >= 1 && v <= 100 {
								val := v
								info.TargetSDK = &val
							}
						}
					}
				case elemName == "application" && parent == "manifest":
					appEnabled = true
					for _, a := range attrs {
						if a.resID == attrEnabled || (a.resID == 0 && a.name == "enabled") {
							if v, ok := attrBool(a); ok {
								appEnabled = v
							}
						}
					}
				case (elemName == "activity" || elemName == "activity-alias") && parent == "application":
					actEnabled = true
					actExported = true
					for _, a := range attrs {
						switch {
						case a.resID == attrEnabled || (a.resID == 0 && a.name == "enabled"):
							if v, ok := attrBool(a); ok {
								actEnabled = v
							}
						case a.resID == attrExported || (a.resID == 0 && a.name == "exported"):
							if v, ok := attrBool(a); ok {
								actExported = v
							}
						}
					}
				case elemName == "intent-filter" && (parent == "activity" || parent == "activity-alias"):
					if appEnabled && actEnabled && actExported {
						inIntentFilter = true
						filterHasMain = false
						filterHasLauncher = false
					}
				case elemName == "action" && parent == "intent-filter" && inIntentFilter:
					for _, a := range attrs {
						if a.resID == attrName || (a.resID == 0 && a.name == "name") {
							if a.strVal == "android.intent.action.MAIN" {
								filterHasMain = true
							}
						}
					}
				case elemName == "category" && parent == "intent-filter" && inIntentFilter:
					for _, a := range attrs {
						if a.resID == attrName || (a.resID == 0 && a.name == "name") {
							if a.strVal == "android.intent.category.LAUNCHER" {
								filterHasLauncher = true
							}
						}
					}
				}
			}
			stack = append(stack, elemName)
		case resXMLEndElem:
			elemName, err := parseEndElemName(chunk, hdr, strs)
			if err != nil {
				return Info{}, bad(err.Error())
			}
			if elemName == "intent-filter" && inIntentFilter {
				if filterHasMain && filterHasLauncher {
					info.HasLauncherActivity = true
				}
				inIntentFilter = false
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
		off += size
	}
	if !sawRoot {
		return Info{}, bad("has no root element")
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
