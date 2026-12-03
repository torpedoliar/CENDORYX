// Package apkinfotest builds small synthetic APKs for tests: a zip with a binary
// AndroidManifest.xml and, optionally, an APK Signing Block carrying one certificate.
package apkinfotest

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"time"
	"unicode/utf16"
)

// Signing block IDs.
const (
	SchemeV2 = 0x7109871a
	SchemeV3 = 0xf05368c0
)

// ManifestOptions configures synthetic manifest elements for tests.
type ManifestOptions struct {
	MinSDK              int
	TargetSDK           int
	HasLauncherActivity bool
	ActivityDisabled    bool
	ActivityUnexported  bool
}

// Manifest encodes <manifest package=… versionCode=… versionName=…/> the way aapt2 does: a
// UTF-16 string pool, a resource map, and one start element with typed attributes.
func Manifest(pkg string, versionCode uint32, versionName string) []byte {
	return ManifestWithOptions(pkg, versionCode, versionName, ManifestOptions{})
}

// ManifestWithOptions encodes a synthetic binary AndroidManifest.xml with optional uses-sdk
// and launcher activity elements.
func ManifestWithOptions(pkg string, versionCode uint32, versionName string, opts ManifestOptions) []byte {
	strs := []string{
		"name",                             // 0 -> 0x01010003
		"enabled",                          // 1 -> 0x0101000e
		"exported",                         // 2 -> 0x01010010
		"minSdkVersion",                    // 3 -> 0x0101020c
		"versionCode",                      // 4 -> 0x0101021b
		"versionName",                      // 5 -> 0x0101021c
		"targetSdkVersion",                 // 6 -> 0x01010270
		"package",                          // 7
		"manifest",                         // 8
		"uses-sdk",                         // 9
		"application",                      // 10
		"activity",                         // 11
		"intent-filter",                    // 12
		"action",                           // 13
		"category",                         // 14
		pkg,                                // 15
		versionName,                        // 16
		"android.intent.action.MAIN",       // 17
		"android.intent.category.LAUNCHER", // 18
		pkg + ".MainActivity",              // 19
		"",                                 // 20
	}
	var pool bytes.Buffer
	var offsets []uint32
	for _, s := range strs {
		offsets = append(offsets, uint32(pool.Len()))
		u := utf16.Encode([]rune(s))
		_ = binary.Write(&pool, binary.LittleEndian, uint16(len(u)))
		for _, c := range u {
			_ = binary.Write(&pool, binary.LittleEndian, c)
		}
		_ = binary.Write(&pool, binary.LittleEndian, uint16(0))
	}
	for pool.Len()%4 != 0 {
		pool.WriteByte(0)
	}
	w := func(b *bytes.Buffer, v any) { _ = binary.Write(b, binary.LittleEndian, v) }
	hdr := uint32(28)
	stringsStart := hdr + uint32(4*len(strs))
	var sp bytes.Buffer
	w(&sp, uint16(0x0001))
	w(&sp, uint16(hdr))
	w(&sp, stringsStart+uint32(pool.Len()))
	w(&sp, uint32(len(strs)))
	w(&sp, uint32(0))
	w(&sp, uint32(0)) // UTF-16
	w(&sp, stringsStart)
	w(&sp, uint32(0))
	for _, o := range offsets {
		w(&sp, o)
	}
	sp.Write(pool.Bytes())

	var rm bytes.Buffer // resource map matching indices 0..6
	resIDs := []uint32{0x01010003, 0x0101000e, 0x01010010, 0x0101020c, 0x0101021b, 0x0101021c, 0x01010270}
	w(&rm, uint16(0x0180))
	w(&rm, uint16(8))
	w(&rm, uint32(8+4*len(resIDs)))
	for _, id := range resIDs {
		w(&rm, id)
	}

	none := uint32(0xffffffff)
	var elems bytes.Buffer
	type rawAttr struct {
		name, raw uint32
		typ       uint8
		data      uint32
	}
	writeStart := func(elemIdx uint32, attrs ...rawAttr) {
		var el bytes.Buffer
		w(&el, uint16(0x0102))
		w(&el, uint16(16))
		w(&el, uint32(16+20+len(attrs)*20))
		w(&el, uint32(1))
		w(&el, none)
		w(&el, none)
		w(&el, elemIdx)
		w(&el, uint16(20))
		w(&el, uint16(20))
		w(&el, uint16(len(attrs)))
		w(&el, uint16(0))
		w(&el, uint16(0))
		w(&el, uint16(0))
		for _, a := range attrs {
			w(&el, none)
			w(&el, a.name)
			w(&el, a.raw)
			w(&el, uint16(8))
			el.WriteByte(0)
			el.WriteByte(a.typ)
			w(&el, a.data)
		}
		elems.Write(el.Bytes())
	}
	writeEnd := func(elemIdx uint32) {
		w(&elems, uint16(0x0103))
		w(&elems, uint16(16))
		w(&elems, uint32(24))
		w(&elems, uint32(1))
		w(&elems, none)
		w(&elems, none)
		w(&elems, elemIdx)
	}

	writeStart(8,
		rawAttr{4, none, 0x10, versionCode},
		rawAttr{5, 16, 0x03, 16},
		rawAttr{7, 15, 0x03, 15},
	)
	if opts.MinSDK > 0 || opts.TargetSDK > 0 {
		var sdkAttrs []rawAttr
		if opts.MinSDK > 0 {
			sdkAttrs = append(sdkAttrs, rawAttr{3, none, 0x10, uint32(opts.MinSDK)})
		}
		if opts.TargetSDK > 0 {
			sdkAttrs = append(sdkAttrs, rawAttr{6, none, 0x10, uint32(opts.TargetSDK)})
		}
		writeStart(9, sdkAttrs...)
		writeEnd(9)
	}
	if opts.HasLauncherActivity {
		writeStart(10)
		actAttrs := []rawAttr{{0, 19, 0x03, 19}}
		if opts.ActivityDisabled {
			actAttrs = append(actAttrs, rawAttr{1, none, 0x12, 0})
		}
		if opts.ActivityUnexported {
			actAttrs = append(actAttrs, rawAttr{2, none, 0x12, 0})
		}
		writeStart(11, actAttrs...)
		writeStart(12)
		writeStart(13, rawAttr{0, 17, 0x03, 17})
		writeEnd(13)
		writeStart(14, rawAttr{0, 18, 0x03, 18})
		writeEnd(14)
		writeEnd(12)
		writeEnd(11)
		writeEnd(10)
	}
	writeEnd(8)

	body := append(append(sp.Bytes(), rm.Bytes()...), elems.Bytes()...)
	var out bytes.Buffer
	w(&out, uint16(0x0003))
	w(&out, uint16(8))
	w(&out, uint32(8+len(body)))
	out.Write(body)
	return out.Bytes()
}

// Cert returns a fresh self-signed certificate DER.
func Cert() []byte {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "Test Signer"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	return der
}

func lp(b []byte) []byte {
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	return out
}

// SigningBlock wraps one signer carrying cert in an APK Signing Block under scheme id.
func SigningBlock(cert []byte, id uint32) []byte {
	signedData := append(append(lp(nil), lp(lp(cert))...), lp(nil)...)
	signer := append(append(lp(signedData), lp(nil)...), lp([]byte("pubkey"))...)
	value := lp(lp(signer))
	var pairs bytes.Buffer
	_ = binary.Write(&pairs, binary.LittleEndian, uint64(4+len(value)))
	_ = binary.Write(&pairs, binary.LittleEndian, id)
	pairs.Write(value)
	size := uint64(pairs.Len() + 8 + 16)
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, size)
	b.Write(pairs.Bytes())
	_ = binary.Write(&b, binary.LittleEndian, size)
	b.WriteString("APK Sig Block 42")
	return b.Bytes()
}

// APK builds a zip with manifest and, when block is set, inserts the signing block right
// before the central directory (fixing the EOCD offset), as apksigner does.
func APK(manifest, block []byte) []byte {
	return APKWithLibs(manifest, block, nil)
}

// APKWithLibs builds a signed/unsigned APK carrying optional native ABI libraries (e.g. "arm64-v8a").
func APKWithLibs(manifest, block []byte, abis []string) []byte {
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	f, _ := zw.Create("AndroidManifest.xml")
	_, _ = f.Write(manifest)
	g, _ := zw.Create("classes.dex")
	_, _ = g.Write([]byte("dex\n035"))
	for _, abi := range abis {
		lf, _ := zw.Create("lib/" + abi + "/libapp.so")
		_, _ = lf.Write([]byte("elf"))
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	raw := z.Bytes()
	if block == nil {
		return raw
	}
	eocd := bytes.LastIndex(raw, []byte{0x50, 0x4b, 0x05, 0x06})
	cd := binary.LittleEndian.Uint32(raw[eocd+16:])
	out := append(append(append([]byte{}, raw[:cd]...), block...), raw[cd:]...)
	binary.LittleEndian.PutUint32(out[int(eocd)+len(block)+16:], cd+uint32(len(block)))
	return out
}

// Signed is a signed APK for pkg; cert is returned so the caller can compute the checksum.
func Signed(pkg string, versionCode uint32, versionName string) (apk, cert []byte) {
	cert = Cert()
	return APK(Manifest(pkg, versionCode, versionName), SigningBlock(cert, SchemeV2)), cert
}

// SignedLaunchable is a signed APK with SDK bounds, launcher activity, and optional native ABIs.
func SignedLaunchable(pkg string, versionCode uint32, versionName string, minSDK, targetSDK int, abis ...string) (apk, cert []byte) {
	cert = Cert()
	m := ManifestWithOptions(pkg, versionCode, versionName, ManifestOptions{
		MinSDK: minSDK, TargetSDK: targetSDK, HasLauncherActivity: true,
	})
	return APKWithLibs(m, SigningBlock(cert, SchemeV3), abis), cert
}
