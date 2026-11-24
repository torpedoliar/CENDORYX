// loadagent generates ordinary enrollment and heartbeat traffic in a local lab only.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func labOrigin(raw string) error {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("target must be an HTTPS loopback IP origin with explicit port")
	}
	return nil
}

func post(ctx context.Context, c *http.Client, base, path, token string, in, out any, want int) error {
	return request(ctx, c, base, path, token, "", "", in, out, want)
}

func request(ctx context.Context, c *http.Client, base, path, token, cookie, idempotency string, in, out any, want int) error {
	var body io.Reader
	method := http.MethodGet
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		method = http.MethodPost
	}
	r, e := http.NewRequestWithContext(ctx, method, base+path, body)
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	if idempotency != "" {
		r.Header.Set("Idempotency-Key", idempotency)
	}
	res, e := c.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		return fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
	}
	_, e = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	return e
}

type labAgent struct {
	id, cursor string
	client     *http.Client
}

func simulate(ctx context.Context, base, token, serial string, roots *x509.CertPool, retain chan<- labAgent) (time.Duration, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return 0, e
	}
	csr, e := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if e != nil {
		return 0, e
	}
	config := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	transport := &http.Transport{TLSClientConfig: config}
	defer transport.CloseIdleConnections()
	c := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var enrolled struct {
		Certificate string `json:"certificate"`
		ID          string `json:"device_id"`
	}
	e = post(ctx, c, base, "/v1/agent/enroll", token, map[string]any{"device_key": serial, "serial_number": serial, "platform": "android", "csr_der": csr}, &enrolled, 201)
	if e != nil {
		return 0, e
	}
	der, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return 0, e
	}
	cert, e := tls.X509KeyPair([]byte(enrolled.Certificate), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if e != nil {
		return 0, fmt.Errorf("enrollment did not return a usable mTLS certificate: %w", e)
	}
	agentTransport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}}
	defer agentTransport.CloseIdleConnections()
	agent := &http.Client{Transport: agentTransport, Timeout: 60 * time.Second, CheckRedirect: c.CheckRedirect}
	start := time.Now()
	e = post(ctx, agent, base, "/v1/agent/heartbeat", "", struct{}{}, nil, 200)
	heartbeat := time.Since(start)
	if e != nil {
		return 0, e
	}
	var eventID [16]byte
	if _, e := rand.Read(eventID[:]); e != nil {
		return 0, e
	}
	eventID[6] = eventID[6]&0x0f | 0x40
	eventID[8] = eventID[8]&0x3f | 0x80
	var events struct {
		Results []struct{ Disposition string }
	}
	e = post(ctx, agent, base, "/v1/agent/events", "", map[string]any{"events": []any{map[string]any{
		"client_event_id": fmt.Sprintf("%x-%x-%x-%x-%x", eventID[:4], eventID[4:6], eventID[6:8], eventID[8:10], eventID[10:]),
		"sequence":        1, "kind": "agent_lifecycle", "payload": map[string]string{"event": "started"}, "occurred_at": time.Now().UTC().Format(time.RFC3339),
	}}}, &events, 200)
	if e != nil {
		return 0, e
	}
	if len(events.Results) != 1 || events.Results[0].Disposition != "ACCEPTED" {
		return 0, errors.New("agent event was not accepted")
	}
	var signal struct {
		Cursor string `json:"cursor"`
		Hold   int    `json:"hold_seconds"`
	}
	if e = post(ctx, agent, base, "/v1/agent/signal", "", struct{}{}, &signal, 200); e != nil {
		return 0, e
	}
	if signal.Cursor == "" {
		return 0, errors.New("signal returned no cursor")
	}
	if e = post(ctx, agent, base, "/v1/agent/signal", "", map[string]any{"cursor": signal.Cursor, "hold_seconds": 1}, &signal, 200); e != nil {
		return 0, e
	}
	if signal.Hold != 1 {
		return 0, errors.New("signal did not hold")
	}
	if retain != nil {
		retain <- labAgent{enrolled.ID, signal.Cursor, agent}
	}
	return heartbeat, nil
}

// heartbeatOffset spreads agent i of n evenly across window, like real agents whose
// periodic sync is not synchronised to one instant.
func heartbeatOffset(i, n int, window time.Duration) time.Duration {
	if n <= 0 || window <= 0 {
		return 0
	}
	return window * time.Duration(i) / time.Duration(n)
}

// cgroupCPU returns cumulative CPU microseconds of this container (Linux cgroup v2).
func cgroupCPU() (int64, bool) {
	b, err := os.ReadFile("/sys/fs/cgroup/cpu.stat")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func p95(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return samples[(95*len(samples)+99)/100-1]
}

func run() error {
	base := flag.String("url", "", "HTTPS origin of local lab proxy")
	ca := flag.String("ca", "", "agent server CA PEM")
	n := flag.Int("agents", 1, "number of simulated local agents (max 4000)")
	workers := flag.Int("workers", 8, "maximum concurrent enrollments (max 32)")
	interval := flag.Duration("enroll-interval", 12*time.Second, "interval between enrollment starts (min 200ms)")
	admin := flag.String("admin-url", "", "HTTP loopback lab dashboard origin")
	fanout := flag.Int("fanout", 0, "number of lab ring commands (max 1000)")
	spread := flag.Duration("heartbeat-spread", 0, "spread fleet heartbeats across this window (0 = simultaneous burst, max 15m)")
	flag.Parse()
	var retained chan labAgent
	if *admin != "" {
		if !strings.HasPrefix(*admin, "http://") || labOrigin("https://"+strings.TrimPrefix(*admin, "http://")) != nil || *fanout < 0 || *fanout > min(1000, *n) || os.Getenv("CENDORYX_LOAD_COOKIE") == "" || *n < 1 || *n > 4000 {
			return errors.New("invalid lab dashboard origin, fanout, or missing session cookie")
		}
		retained = make(chan labAgent, *n)
	} else if *fanout != 0 {
		return errors.New("fanout needs lab dashboard")
	}
	if e := labOrigin(*base); e != nil {
		return e
	}
	token := os.Getenv("CENDORYX_LOAD_ENROLL_TOKEN")
	if *n < 1 || *n > 4000 || *workers < 1 || *workers > 32 || *interval < 200*time.Millisecond || token == "" {
		return errors.New("invalid lab limits or missing CENDORYX_LOAD_ENROLL_TOKEN")
	}
	pem, e := os.ReadFile(*ca)
	if e != nil {
		return e
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return errors.New("invalid CA PEM")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	jobs := make(chan int)
	results := make(chan time.Duration, *n)
	errs := make(chan error, 1)
	var wg sync.WaitGroup
	runID := time.Now().UnixNano()
	for range *workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				d, e := simulate(ctx, *base, token, fmt.Sprintf("load-%d-%d", runID, i), roots, retained)
				if e != nil {
					select {
					case errs <- e:
					default:
					}
					cancel()
					return
				}
				results <- d
			}
		}()
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
loop:
	for i := 0; i < *n; i++ {
		if i > 0 {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				break loop
			}
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
			break loop
		}
	}
	close(jobs)
	wg.Wait()
	close(results)
	var ds []time.Duration
	for d := range results {
		ds = append(ds, d)
	}
	if len(ds) > 0 {
		fmt.Printf("heartbeat_samples=%d heartbeat_p95=%s\n", len(ds), p95(ds))
	}
	select {
	case e := <-errs:
		return e
	default:
		if retained != nil {
			close(retained)
			fleet := make([]labAgent, 0, *n)
			for a := range retained {
				fleet = append(fleet, a)
			}
			if *spread < 0 || *spread > 15*time.Minute {
				return errors.New("heartbeat-spread must be 0..15m")
			}
			return exerciseFleet(ctx, *base, *admin, os.Getenv("CENDORYX_LOAD_COOKIE"), *fanout, *spread, fleet)
		}
		return nil
	}
}

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
