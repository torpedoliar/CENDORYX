package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"time"
)

// downloadIdleTimeout is how long one write of a download may stall before the connection is
// cut. downloadMaxDuration ends one request however it moves, so a trickling client cannot
// hold it forever; the client resumes with Range.
var (
	downloadIdleTimeout = 5 * time.Minute
	downloadMaxDuration = 2 * time.Hour
)

// serveDownload sends content-addressed bytes with Range support. The strong ETag lets a
// client resume with If-Range and get the whole file again if the bytes are not the same.
// The caller has already authorised the request and sets Content-Type.
func serveDownload(w http.ResponseWriter, r *http.Request, sha string, modtime time.Time, content io.ReadSeeker) {
	releaseAgentSlot(r)
	w.Header().Set("X-Cendoryx-Sha256", sha)
	w.Header().Set("ETag", `"`+sha+`"`)
	iw := &idleWriter{ResponseWriter: w, rc: http.NewResponseController(w), path: r.URL.Path,
		end: time.Now().Add(downloadMaxDuration)}
	iw.extend()
	http.ServeContent(iw, r, "", modtime, content)
}

// idleWriter moves the write deadline forward on every write, never past end. It deliberately does not
// implement io.ReaderFrom, so ServeContent copies through Write in small chunks.
type idleWriter struct {
	http.ResponseWriter
	rc   *http.ResponseController
	path string
	end  time.Time
}

func (w *idleWriter) extend() {
	deadline := time.Now().Add(downloadIdleTimeout)
	if deadline.After(w.end) {
		deadline = w.end
	}
	_ = w.rc.SetWriteDeadline(deadline)
}

func (w *idleWriter) Write(p []byte) (int, error) {
	w.extend()
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		slog.Warn("download interrupted", "path", w.path, "error", err)
	}
	return n, err
}
