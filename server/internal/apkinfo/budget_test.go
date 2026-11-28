package apkinfo

import (
	"encoding/binary"
	"strings"
	"testing"
)

// The parser must charge decoded string bytes against the manifest bytes it accepted.
// Without that budget, a hand-built pool whose offsets all alias one long string makes the
// work grow with entries times string length while the input grows four bytes per entry.
func TestStringPoolChargesWorkAgainstTheAcceptedBytes(t *testing.T) {
	const chars = 4096
	manifest := aliasPoolManifest(2000, chars)
	if len(manifest) > 64<<10 {
		t.Fatalf("fixture grew to %d bytes; the point is a small input", len(manifest))
	}
	_, err := parseManifest(manifest)
	if err == nil || !strings.Contains(err.Error(), "beyond the accepted bytes") {
		t.Fatalf("err = %v, want the decode budget to reject the aliased pool", err)
	}
}

// A pool of distinct, in-range strings inside the budget still decodes: the guard must not
// reject a well-formed manifest.
func TestStringPoolAcceptsDistinctEntriesInsideTheBudget(t *testing.T) {
	manifest := poolManifest(4, 8, true)
	pool := int(binary.LittleEndian.Uint16(manifest[2:]))
	got, err := stringPool(manifest[pool:])
	if err != nil {
		t.Fatalf("stringPool on a valid pool: %v", err)
	}
	if len(got) != 4 || got[1] != "aaaaaaaa" {
		t.Fatalf("pool = %q", got)
	}
}

// aliasPoolManifest keeps the alias shape for the budget test.
func aliasPoolManifest(count, chars int) []byte { return poolManifest(count, chars, false) }

// poolManifest builds a binary-XML buffer with one string-pool chunk. When distinct is
// false every entry aliases the same string, which is the amplification shape; when true
// each entry owns its string. It is a parser fixture, not an APK.
func poolManifest(count, chars int, distinct bool) []byte {
	const hdrSize = 28
	stride := 2 + 2*chars + 2
	bodies := 1
	if distinct {
		bodies = count
	}
	body := make([]byte, 0, stride*bodies)
	for b := 0; b < bodies; b++ {
		body = binary.LittleEndian.AppendUint16(body, uint16(chars))
		for i := 0; i < chars; i++ {
			body = binary.LittleEndian.AppendUint16(body, 'a')
		}
		body = binary.LittleEndian.AppendUint16(body, 0)
	}

	pool := make([]byte, hdrSize)
	binary.LittleEndian.PutUint16(pool[0:], resStringPool)
	binary.LittleEndian.PutUint16(pool[2:], hdrSize)
	binary.LittleEndian.PutUint32(pool[8:], uint32(count))
	binary.LittleEndian.PutUint32(pool[20:], uint32(hdrSize+4*count))
	for i := 0; i < count; i++ {
		off := 0
		if distinct {
			off = i * stride
		}
		pool = binary.LittleEndian.AppendUint32(pool, uint32(off))
	}
	pool = append(pool, body...)
	binary.LittleEndian.PutUint32(pool[4:], uint32(len(pool)))

	res := make([]byte, 8)
	binary.LittleEndian.PutUint16(res[0:], resXML)
	binary.LittleEndian.PutUint16(res[2:], 8)
	binary.LittleEndian.PutUint32(res[4:], uint32(8+len(pool)))
	return append(res, pool...)
}
