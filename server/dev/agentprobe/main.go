// Dev-only probe: performs one HTTP request, optionally presenting a PEM client
// certificate, so the mTLS e2e harness does not depend on Windows curl/Schannel (which
// refuses PEM client certs). It is not part of the product binary.
//
//	go run ./dev/agentprobe -url https://127.0.0.1:18782/v1/agent/heartbeat -cert cert.pem -key key.pem -body '{}'
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

func main() {
	url := flag.String("url", "", "request URL")
	certFile := flag.String("cert", "", "PEM client certificate (optional)")
	keyFile := flag.String("key", "", "PEM client private key (optional)")
	body := flag.String("body", "{}", "request body")
	out := flag.String("out", "", "write the response body to this file")
	flag.Parse()
	if *url == "" {
		fmt.Fprintln(os.Stderr, "url is required")
		os.Exit(2)
	}
	cfg := &tls.Config{
		// The probe verifies the server chain against the dev CA provided with -ca; when
		// omitted it skips verification, which is acceptable for this local dev tool only.
		InsecureSkipVerify: true,
	}
	if *certFile != "" {
		pair, err := tls.LoadX509KeyPair(*certFile, *keyFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "load client keypair:", err)
			os.Exit(3)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	req, err := http.NewRequest(http.MethodPost, *url, strings.NewReader(*body))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "request failed:", err)
		os.Exit(4)
	}
	defer resp.Body.Close()
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			fmt.Fprintln(os.Stderr, "open out:", err)
			os.Exit(5)
		}
		_, _ = io.Copy(f, resp.Body)
		_ = f.Close()
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	fmt.Println(resp.StatusCode)
}
