// Command devproxy stands in for Zoraxy / Nginx Proxy Manager on a development machine
// (pilot plan Task 3): a TCP stream proxy for the agent listener (TLS passes through
// untouched, like Zoraxy's Stream Proxy) and an HTTP reverse proxy for the dashboard that
// appends X-Forwarded-For and sets X-Forwarded-Proto, like Zoraxy's HTTP Proxy.
//
//	go run ./dev/devproxy -tcp 127.0.0.1:18782=127.0.0.1:18783 -http 127.0.0.1:18780=http://127.0.0.1:18781
package main

import (
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
)

type pairs []string

func (p *pairs) String() string     { return strings.Join(*p, ",") }
func (p *pairs) Set(v string) error { *p = append(*p, v); return nil }

func main() {
	var tcp, web pairs
	flag.Var(&tcp, "tcp", "listen=target TCP stream (repeatable)")
	flag.Var(&web, "http", "listen=http://target HTTP reverse proxy (repeatable)")
	proto := flag.String("proto", "https", "X-Forwarded-Proto the HTTP proxy reports")
	cert := flag.String("cert", "", "serve the HTTP proxies over TLS with this certificate")
	key := flag.String("key", "", "private key for -cert")
	flag.Parse()
	if len(tcp)+len(web) == 0 {
		log.Fatal("nothing to proxy: pass -tcp and/or -http")
	}
	var wg sync.WaitGroup
	for _, p := range tcp {
		listen, target, ok := strings.Cut(p, "=")
		if !ok {
			log.Fatalf("bad -tcp %q", p)
		}
		wg.Add(1)
		go func() { defer wg.Done(); streamProxy(listen, target) }()
	}
	for _, p := range web {
		listen, target, ok := strings.Cut(p, "=")
		if !ok {
			log.Fatalf("bad -http %q", p)
		}
		u, err := url.Parse(target)
		if err != nil {
			log.Fatal(err)
		}
		rp := httputil.NewSingleHostReverseProxy(u)
		base := rp.Director
		rp.Director = func(r *http.Request) {
			base(r) // appends the peer to X-Forwarded-For
			r.Header.Set("X-Forwarded-Proto", *proto)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("http proxy %s -> %s", listen, target)
			if *cert != "" {
				log.Fatal(http.ListenAndServeTLS(listen, *cert, *key, rp))
			}
			log.Fatal(http.ListenAndServe(listen, rp))
		}()
	}
	wg.Wait()
}

func streamProxy(listen, target string) {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("tcp stream %s -> %s", listen, target)
	var n atomic.Int64
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		id := n.Add(1)
		go func() {
			defer c.Close()
			up, err := net.Dial("tcp", target)
			if err != nil {
				log.Printf("#%d dial %s: %v", id, target, err)
				return
			}
			defer up.Close()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
			go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
			<-done
		}()
	}
}
