package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

// Client talks to a local cendoryx-updater HTTP daemon using its bearer token.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

type HealthStatus struct {
	Configured        bool        `json:"configured"`
	Reachable         bool        `json:"reachable"`
	Version           string      `json:"version,omitempty"`
	Product           string      `json:"product,omitempty"`
	Mode              string      `json:"mode,omitempty"`
	Busy              bool        `json:"busy"`
	RollbackAvailable bool        `json:"rollback_available"`
	RollbackToVersion string      `json:"rollback_to_version,omitempty"`
	Error             string      `json:"error,omitempty"`
	History           []RunRecord `json:"history,omitempty"`
}

func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
		HTTP:    &http.Client{Timeout: 10 * time.Minute},
	}
}

func (c *Client) Configured() bool {
	return c != nil && c.BaseURL != "" && c.Token != ""
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (c *Client) Health(ctx context.Context) HealthStatus {
	if !c.Configured() {
		return HealthStatus{Configured: false, Reachable: false, Error: "updater service is not configured"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/health", nil)
	if err != nil {
		return HealthStatus{Configured: true, Reachable: false, Error: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return HealthStatus{Configured: true, Reachable: false, Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthStatus{Configured: true, Reachable: false, Error: fmt.Sprintf("updater returned HTTP %d", resp.StatusCode)}
	}
	var out HealthStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return HealthStatus{Configured: true, Reachable: false, Error: "invalid updater health payload"}
	}
	out.Configured = true
	out.Reachable = true
	return out
}

func (c *Client) History(ctx context.Context) ([]RunRecord, error) {
	if !c.Configured() {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/history", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("updater returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Runs []RunRecord `json:"runs"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out.Runs, nil
}

type ApplyParams struct {
	Filename       string
	Bundle         io.Reader
	Trigger        string
	CurrentVersion string
	LicensePayload *license.Payload
	Async          bool
}

func (c *Client) Apply(ctx context.Context, p ApplyParams) (RunRecord, error) {
	if !c.Configured() {
		return RunRecord{}, errors.New("updater service is not configured")
	}
	if p.Filename == "" {
		p.Filename = "bundle.tar.gz"
	}
	if p.Trigger == "" {
		p.Trigger = "manual"
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		var writeErr error
		defer func() {
			if closeErr := mw.Close(); closeErr != nil && writeErr == nil {
				writeErr = closeErr
			}
			_ = pw.CloseWithError(writeErr)
		}()
		writeField := func(name, val string) error {
			if val == "" {
				return nil
			}
			return mw.WriteField(name, val)
		}
		if err := writeField("trigger", p.Trigger); err != nil {
			writeErr = err
			return
		}
		if err := writeField("current_version", p.CurrentVersion); err != nil {
			writeErr = err
			return
		}
		if p.Async {
			if err := writeField("async", "1"); err != nil {
				writeErr = err
				return
			}
		}
		if p.LicensePayload != nil {
			b, err := json.Marshal(p.LicensePayload)
			if err != nil {
				writeErr = err
				return
			}
			if err := writeField("license_payload", string(b)); err != nil {
				writeErr = err
				return
			}
		}
		fw, err := mw.CreateFormFile("bundle", filepath.Base(p.Filename))
		if err != nil {
			writeErr = err
			return
		}
		if _, err := io.Copy(fw, p.Bundle); err != nil {
			writeErr = err
			return
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/apply", pr)
	if err != nil {
		return RunRecord{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return RunRecord{}, err
	}
	defer resp.Body.Close()

	var body struct {
		Status string    `json:"status"`
		Reason string    `json:"reason"`
		Run    RunRecord `json:"run"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(raw, &body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		msg := strings.TrimSpace(body.Reason)
		if msg == "" {
			msg = fmt.Sprintf("updater returned HTTP %d", resp.StatusCode)
		}
		return body.Run, errors.New(msg)
	}
	return body.Run, nil
}

// Rollback asks the local updater daemon to restore the previous native binaries.
func (c *Client) Rollback(ctx context.Context, trigger string, async bool) (RunRecord, error) {
	if !c.Configured() {
		return RunRecord{}, errors.New("updater service is not configured")
	}
	if strings.TrimSpace(trigger) == "" {
		trigger = "rollback"
	}
	payload, err := json.Marshal(struct {
		Trigger string `json:"trigger"`
		Async   bool   `json:"async"`
	}{
		Trigger: trigger,
		Async:   async,
	})
	if err != nil {
		return RunRecord{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/rollback", bytes.NewReader(payload))
	if err != nil {
		return RunRecord{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return RunRecord{}, err
	}
	defer resp.Body.Close()

	var body struct {
		Status string    `json:"status"`
		Reason string    `json:"reason"`
		Run    RunRecord `json:"run"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = json.Unmarshal(raw, &body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		msg := strings.TrimSpace(body.Reason)
		if msg == "" {
			msg = fmt.Sprintf("updater returned HTTP %d", resp.StatusCode)
		}
		return body.Run, errors.New(msg)
	}
	return body.Run, nil
}

// BuildReleaseTarGz packages a verified release manifest + local artifacts into a .tar.gz bundle.
func BuildReleaseTarGz(storageDir string, m release.Manifest, rawManifest []byte, w io.Writer) error {
	if len(rawManifest) == 0 {
		var err error
		rawManifest, err = json.MarshalIndent(m, "", "  ")
		if err != nil {
			return err
		}
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	if err := addTarEntry(tw, "manifest.json", int64(len(rawManifest)), 0o644, bytes.NewReader(rawManifest)); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		return err
	}
	for _, a := range m.Artifacts {
		if a.Kind == "docker" || a.Filename == "" {
			continue
		}
		if !release.SafeFilename(a.Filename) {
			_ = tw.Close()
			_ = gz.Close()
			return fmt.Errorf("unsafe artifact filename %q", a.Filename)
		}
		full := filepath.Join(storageDir, a.Filename)
		if err := release.VerifyArtifactFile(a, full, nil); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return err
		}
		f, err := os.Open(full)
		if err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return err
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			_ = tw.Close()
			_ = gz.Close()
			return err
		}
		err = addTarEntry(tw, a.Filename, st.Size(), 0o644, f)
		_ = f.Close()
		if err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return err
		}
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return err
	}
	return gz.Close()
}

func addTarEntry(tw *tar.Writer, name string, size, mode int64, r io.Reader) error {
	if err := tw.WriteHeader(&tar.Header{
		Name: name,
		Mode: mode,
		Size: size,
	}); err != nil {
		return err
	}
	_, err := io.Copy(tw, r)
	return err
}
