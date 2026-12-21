package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/mappack"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// The local basemap package (revisi pilot item 257, plan Task 4). Every route is a read
// behind the existing devices.read capability: no new authorization is introduced, and a
// read-only license (expired/revoked) still permits these routes because they never
// mutate. The client never names a file: tiles, style and glyph names are fixed here or
// validated by shape, and the loader confines everything to the package root.

const (
	mapTilesPath  = "/v1/maps/tiles.pmtiles"
	mapStylePath  = "/v1/maps/style.json"
	mapGlyphsPath = "/v1/maps/glyphs/{fontstack}/{range}"
)

// mapConfigDTO is what the dashboard reads to decide between the local basemap and a
// 2D/list fallback. A missing or invalid package is a 200 with a state, never a 500.
type mapConfigDTO struct {
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Version      string `json:"version,omitempty"`
	Attribution  string `json:"attribution,omitempty"`
	License      string `json:"license,omitempty"`
	MinZoom      int    `json:"min_zoom,omitempty"`
	MaxZoom      int    `json:"max_zoom,omitempty"`
	HasBuildings bool   `json:"has_buildings,omitempty"`
	// Progress of a running verification, in bytes of the archive.
	ProgressBytes int64  `json:"progress_bytes,omitempty"`
	TotalBytes    int64  `json:"total_bytes,omitempty"`
	TilesURL      string `json:"tiles_url,omitempty"`
	StyleURL      string `json:"style_url,omitempty"`
	GlyphsURL     string `json:"glyphs_url,omitempty"`
}

// registerMapRoutes mounts the map routes only when a store is configured: without a
// package directory the feature is off, exactly like every other optional store.
func registerMapRoutes(mux *http.ServeMux, opts Options) {
	if opts.MapPack == nil || opts.Auth == nil {
		return
	}
	const reason = "role cannot read devices"
	mux.Handle("GET /v1/maps/config", requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapConfig(w, opts)
	}))
	mux.Handle("POST /v1/maps/reverify", requireWriteOrigin(requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapReverify(w, opts)
	}), opts))
	mux.Handle("GET "+mapTilesPath, requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapTiles(w, r, opts)
	}))
	mux.Handle("HEAD "+mapTilesPath, requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapTiles(w, r, opts)
	}))
	mux.Handle("GET "+mapStylePath, requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapStyle(w, opts)
	}))
	mux.Handle("GET "+mapGlyphsPath, requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleMapGlyph(w, r, opts)
	}))
}

func handleMapConfig(w http.ResponseWriter, opts Options) {
	writeMapConfig(w, opts.MapPack.Inspect())
}

func handleMapReverify(w http.ResponseWriter, opts Options) {
	writeMapConfig(w, opts.MapPack.Reverify())
}

func writeMapConfig(w http.ResponseWriter, st mappack.Status) {
	out := mapConfigDTO{
		State:        st.State,
		Reason:       st.Reason,
		Version:      st.Version,
		Attribution:  st.Attribution,
		License:      st.License,
		MinZoom:      st.MinZoom,
		MaxZoom:      st.MaxZoom,
		HasBuildings: st.HasBuildings,

		ProgressBytes: st.ProgressBytes,
		TotalBytes:    st.TotalBytes,
	}
	if st.State == mappack.StateReady {
		out.TilesURL = mapTilesPath
		out.StyleURL = mapStylePath
		out.GlyphsURL = "/v1/maps/glyphs/{fontstack}/{range}.pbf"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// mapStatusWriter captures the HTTP status written by http.ServeContent so failed tile
// or Range responses (such as 416 or 5xx) are logged without leaking request secrets.
type mapStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *mapStatusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *mapStatusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *mapStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// handleMapTiles serves the verified archive. Range, HEAD and If-Range are the standard
// library's job (http.ServeContent); the reader is a refcounted snapshot that MUST be
// closed, which the deferred Close guarantees for every exit path.
func handleMapTiles(w http.ResponseWriter, r *http.Request, opts Options) {
	reader, info, err := opts.MapPack.OpenPMTiles()
	if err != nil {
		writeMapUnavailable(w, "tiles", err)
		return
	}
	defer func() {
		if cerr := reader.Close(); cerr != nil {
			slog.Warn("map tiles reader close failed", "error", cerr)
		}
	}()
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("Accept-Ranges", "bytes")
	if etag := reader.ETag(); etag != "" {
		w.Header().Set("ETag", etag)
	}
	sw := &mapStatusWriter{ResponseWriter: w}
	// ServeContent answers 206/416/If-Range itself and never buffers the archive.
	http.ServeContent(sw, r, "tiles.pmtiles", info.ModTime(), reader)
	if sw.status >= http.StatusBadRequest {
		logFn := slog.Info
		if sw.status == http.StatusRequestedRangeNotSatisfiable || sw.status >= http.StatusInternalServerError {
			logFn = slog.Error
		}
		logFn("map tile request failed",
			"method", r.Method,
			"status", sw.status,
			"archive_bytes", info.Size(),
			"has_range", r.Header.Get("Range") != "")
	}
}

func handleMapStyle(w http.ResponseWriter, opts Options) {
	body, err := opts.MapPack.ReadStyle()
	if err != nil {
		writeMapUnavailable(w, "style", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// handleMapGlyph serves one glyph range. Shape validation and the manifest listing are the
// loader's job; here a bad name is simply "not found", which reveals nothing about paths.
func handleMapGlyph(w http.ResponseWriter, r *http.Request, opts Options) {
	fontstack := r.PathValue("fontstack")
	rangeFile := r.PathValue("range")
	body, err := opts.MapPack.ReadGlyph(fontstack, rangeFile)
	if err != nil {
		if errors.Is(err, mappack.ErrInvalidPath) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "glyph not found"})
			return
		}
		writeMapUnavailable(w, "glyph", err)
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// writeMapUnavailable answers "not available" without any internal detail: no file path,
// no Go error chain, no hash. The config route is where the UI learns why.
func writeMapUnavailable(w http.ResponseWriter, kind string, err error) {
	if errors.Is(err, mappack.ErrNotReady) {
		slog.Info("map asset unavailable", "kind", kind, "error_class", errorClass(err))
	} else {
		// Only the error class is logged, never its text, in case it carries a path.
		slog.Error("map asset unavailable", "kind", kind, "error_class", errorClass(err))
	}
	writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "map package is not available"})
}

// errorClass names the error type without leaking a message.
func errorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, mappack.ErrNotReady):
		return "not_ready"
	case errors.Is(err, mappack.ErrInvalidPath):
		return "invalid_path"
	default:
		return "io"
	}
}
