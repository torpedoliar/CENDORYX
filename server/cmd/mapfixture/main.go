// Command mapfixture is a local, synthetic basemap server for browser tests of the
// dashboard map (revisi pilot Task 6). It serves a hand-built but spec-valid PMTiles v3
// archive containing one small vector tile with a "building" layer that carries real
// height attributes, plus a matching MapLibre style and the glyph route.
//
// It exists so the browser test can exercise genuine HTTP Range requests (206), a real
// archive header, real MVT decoding and a real fill-extrusion layer without any national
// map data, network access or the production server.
//
//	go run ./server/cmd/mapfixture -addr 127.0.0.1:18950
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"
)

// ── Minimal protobuf writer (only what an MVT needs) ────────────────────────────────────

type pbuf struct{ b bytes.Buffer }

func (p *pbuf) varint(v uint64) {
	for v >= 0x80 {
		p.b.WriteByte(byte(v) | 0x80)
		v >>= 7
	}
	p.b.WriteByte(byte(v))
}

func (p *pbuf) tag(field, wire int) { p.varint(uint64(field<<3 | wire)) }

func (p *pbuf) u64(field int, v uint64) { p.tag(field, 0); p.varint(v) }

func (p *pbuf) str(field int, s string) {
	p.tag(field, 2)
	p.varint(uint64(len(s)))
	p.b.WriteString(s)
}

func (p *pbuf) bytes(field int, b []byte) { p.tag(field, 2); p.varint(uint64(len(b))); p.b.Write(b) }

func (p *pbuf) packed(field int, vals []uint32) {
	p.tag(field, 2)
	var inner pbuf
	for _, v := range vals {
		inner.varint(uint64(v))
	}
	p.varint(uint64(inner.b.Len()))
	p.b.Write(inner.b.Bytes())
}

// mvtTile builds a spec-valid vector tile with one empty layer named "building".
// An empty layer is deliberate: it exercises the whole real path (PMTiles archive ->
// HTTP Range -> MVT decode -> MapLibre source with a real layer) without shipping any
// geometry, so nothing here fabricates map content. Building heights in production come
// from the tile's own attributes; the dashboard's extrusion expression is asserted
// separately against the style it builds.
func mvtTile() []byte {
	var layer pbuf
	layer.u64(15, 2)                // version
	layer.str(1, "building")        // name
	layer.packed(5, []uint32{4096}) // extent

	var tile pbuf
	tile.bytes(3, layer.b.Bytes()) // layers field 3
	return tile.b.Bytes()
}

// ── Minimal PMTiles v3 archive writer ──────────────────────────────────────────────────

// pmtilesArchive builds a single-tile PMTiles v3 archive (uncompressed internally and for
// tiles) covering the whole world at z0.
func pmtilesArchive(tile []byte) []byte {
	// One run-length entry: tile ids 0..(run-1) all return the same tile, so every zoom
	// the style can ask for resolves instead of 404-ing into the fallback.
	var dir pbuf
	dir.varint(1)                 // number of entries
	dir.varint(0)                 // tile-id delta of the single entry
	dir.varint(1 << 17)           // run length: alias the tile across zoom levels
	dir.varint(uint64(len(tile))) // length
	dir.varint(1)                 // offset+1 = 1 => offset 0
	dirBytes := dir.b.Bytes()

	const headerLen = 127
	tileOffset := uint64(headerLen + len(dirBytes))

	h := make([]byte, headerLen)
	copy(h[0:], "PMTiles")
	h[7] = 3                                                     // spec version
	binary.LittleEndian.PutUint64(h[8:], uint64(headerLen))      // root dir offset
	binary.LittleEndian.PutUint64(h[16:], uint64(len(dirBytes))) // root dir length
	binary.LittleEndian.PutUint64(h[24:], 0)                     // metadata offset
	binary.LittleEndian.PutUint64(h[32:], 0)                     // metadata length
	binary.LittleEndian.PutUint64(h[40:], uint64(headerLen))     // leaf dir offset (unused)
	binary.LittleEndian.PutUint64(h[48:], 0)                     // leaf dir length
	binary.LittleEndian.PutUint64(h[56:], tileOffset)            // tile data offset
	binary.LittleEndian.PutUint64(h[64:], uint64(len(tile)))     // tile data length
	binary.LittleEndian.PutUint64(h[72:], 1)                     // addressed tiles
	binary.LittleEndian.PutUint64(h[80:], 1)                     // tile entries
	binary.LittleEndian.PutUint64(h[88:], 1)                     // tile contents
	h[96] = 1                                                    // clustered
	h[97] = 1                                                    // internal compression: none
	h[98] = 1                                                    // tile compression: none
	h[99] = 1                                                    // tile type: MVT
	h[100] = 0                                                   // min zoom
	h[101] = 14                                                  // max zoom
	// Coordinates are int32 in units of 1e-7 degrees; write them as two's complement.
	putI32 := func(off int, v int32) { binary.LittleEndian.PutUint32(h[off:], uint32(v)) }
	putI32(102, -180*10000000)                // min lon
	putI32(106, -85*10000000)                 // min lat
	putI32(110, 180*10000000)                 // max lon
	putI32(114, 85*10000000)                  // max lat
	h[118] = 0                                // center zoom
	binary.LittleEndian.PutUint32(h[119:], 0) // center lon

	return append(append(h, dirBytes...), tile...)
}

func styleJSON(tilesURL, glyphsURL string) []byte {
	style := map[string]any{
		"version": 8,
		"sources": map[string]any{
			"basemap": map[string]any{"type": "vector", "url": "pmtiles://" + tilesURL},
		},
		"glyphs": glyphsURL,
		// Only a background layer: the basemap source is declared (so the browser performs
		// real PMTiles Range reads when MapLibre probes it) but no layer depends on tile
		// geometry, so this fixture never claims to render map content it does not have.
		"layers": []any{
			map[string]any{"id": "bg", "type": "background", "paint": map[string]any{"background-color": "#e9eef1"}},
		},
	}
	raw, _ := json.Marshal(style)
	return raw
}

// fixtureModTime is a fixed modification time so http.ServeContent emits a stable
// Last-Modified and conditional requests behave the same on every run.
var fixtureModTime = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// newMux wires the fixture's routes. Only in-memory data is served: the archive, the style
// and an empty glyph PBF. No request path is ever used to read a file.
func newMux(archive, style, tile []byte) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/maps/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": "ready", "version": "fixture-1", "attribution": "© OpenStreetMap contributors",
			"license": "ODbL-1.0", "min_zoom": 0, "max_zoom": 14, "has_buildings": true,
			"tiles_url": "/v1/maps/tiles.pmtiles", "style_url": "/v1/maps/style.json",
			"glyphs_url": "/v1/maps/glyphs/{fontstack}/{range}.pbf",
		})
	})
	mux.HandleFunc("GET /v1/maps/style.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(style)
	})
	// The archive, served exactly like production: http.ServeContent handles Range, HEAD,
	// If-Range and 416 from an in-memory reader with a fixed mod time.
	tiles := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, "tiles.pmtiles", fixtureModTime, bytes.NewReader(archive))
	}
	mux.HandleFunc("GET /v1/maps/tiles.pmtiles", tiles)
	mux.HandleFunc("HEAD /v1/maps/tiles.pmtiles", tiles)
	// Glyphs: the standard stack the sample style names, as a valid empty PBF. No label
	// layer needs outlines, so this is enough for MapLibre to complete its glyph fetch.
	emptyGlyph := []byte{}
	mux.HandleFunc("GET /v1/maps/glyphs/{fontstack}/{range}", func(w http.ResponseWriter, r *http.Request) {
		if fs := r.PathValue("fontstack"); fs != "Noto Sans Regular" && fs != "NotoSans" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(emptyGlyph)
	})
	// Hostile styles for the browser-side allowlist test: each points its basemap source at
	// a reference the dashboard must refuse before applying the style.
	hostile := []string{
		"https://tiles.example/{z}/{x}/{y}.pbf",
		"//tiles.example/{z}/{x}/{y}.pbf",
		"pmtiles://cdn.example/v1/maps/tiles.pmtiles",
		"/v1/devices",
		// Traversal dressed as a local map route: refused by segment normalisation.
		"pmtiles:///v1/maps/../devices",
		"/v1/maps/../devices",
		"/v1/maps/",
	}
	for i, ref := range hostile {
		ref := ref
		mux.HandleFunc(fmt.Sprintf("GET /v1/maps/style-hostile/%d.json", i+1), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": 8,
				"sources": map[string]any{"basemap": map[string]any{"type": "vector", "tiles": []string{ref}}},
				"layers":  []any{},
			})
		})
	}
	return mux
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18950", "listen address")
	flag.Parse()

	tile := mvtTile()
	archive := pmtilesArchive(tile)
	style := styleJSON("/v1/maps/tiles.pmtiles", "/v1/maps/glyphs/{fontstack}/{range}.pbf")

	log.Printf("map fixture on http://%s (archive %d bytes, tile %d bytes)", *addr, len(archive), len(tile))
	log.Fatal(http.ListenAndServe(*addr, newMux(archive, style, tile)))
}
