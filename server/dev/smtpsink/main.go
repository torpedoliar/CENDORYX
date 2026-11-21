// Command smtpsink is a development SMTP relay that accepts every message and prints it.
// It exists to prove alert delivery end to end without a real mail server:
//
//	go run ./dev/smtpsink -addr 127.0.0.1:2525
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"strings"
	"time"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:2525", "listen address")
	flag.Parse()
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("smtpsink listening on %s", *addr)
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go handle(conn)
	}
}

func handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	r := bufio.NewReader(conn)
	say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	say("220 smtpsink ESMTP")
	var from, to string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			say("250 smtpsink")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = line[10:]
			say("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			to = line[8:]
			say("250 OK")
		case upper == "DATA":
			say("354 go ahead")
			var body strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				body.WriteString(l)
			}
			fmt.Printf("=== MESSAGE from=%s to=%s at=%s\n%s=== END\n", from, to, time.Now().UTC().Format(time.RFC3339), body.String())
			say("250 queued")
		case upper == "QUIT":
			say("221 bye")
			return
		default:
			say("250 OK")
		}
	}
}
