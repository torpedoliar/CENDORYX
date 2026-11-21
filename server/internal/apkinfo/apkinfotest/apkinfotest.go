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

// Manifest encodes <manifest package=… versionCode=… versionName=…/> the way aapt2 does: a
// UTF-16 string pool, a resource map, and one start element with typed attributes.
func Manifest(pkg string, versionCode uint32, versionName string) []byte {
	strs := []string{"versionCode", "versionName", "package", "manifest", pkg, versionName, ""}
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

	var rm bytes.Buffer // resource map: versionCode, versionName
	w(&rm, uint16(0x0180))
	w(&rm, uint16(8))
	w(&rm, uint32(16))
	w(&rm, uint32(0x0101021b))
	w(&rm, uint32(0x0101021c))

	none := uint32(0xffffffff)
	var el bytes.Buffer
	attr := func(name, raw uint32, typ uint8, data uint32) {
		w(&el, none)
		w(&el, name)
		w(&el, raw)
		w(&el, uint16(8))
		el.WriteByte(0)
		el.WriteByte(typ)
		w(&el, data)
	}
	w(&el, uint16(0x0102))
	w(&el, uint16(16))
	w(&el, uint32(16+20+3*20))
	w(&el, uint32(1))
	w(&el, none)
	w(&el, none)
	w(&el, uint32(3)) // "manifest"
	w(&el, uint16(20))
	w(&el, uint16(20))
	w(&el, uint16(3))
	w(&el, uint16(0))
	w(&el, uint16(0))
	w(&el, uint16(0))
	attr(0, none, 0x10, versionCode)
	attr(1, 5, 0x03, 5)
	attr(2, 4, 0x03, 4)

	body := append(append(sp.Bytes(), rm.Bytes()...), el.Bytes()...)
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
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	f, _ := zw.Create("AndroidManifest.xml")
	_, _ = f.Write(manifest)
	g, _ := zw.Create("classes.dex")
	_, _ = g.Write([]byte("dex\n035"))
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
