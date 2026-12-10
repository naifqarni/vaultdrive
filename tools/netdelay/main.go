// Command netdelay is a TCP relay that adds a fixed one-way delay, and
// optionally a bandwidth cap, in each direction. It lets a test on one
// machine see what a client far from the server sees: every byte, and so
// every HTTP/2 flow-control update, arrives one round trip later.
//
//	go run ./tools/netdelay -listen 127.0.0.1:9443 -to 127.0.0.1:443 -rtt 80ms -mbit 100
//
// docs/performance.md ("Uploads") uses it to measure uploads through nginx.
package main

import (
	"flag"
	"io"
	"log"
	"net"
	"time"
)

type chunk struct {
	at   time.Time
	data []byte
}

func main() {
	listen := flag.String("listen", "127.0.0.1:9443", "address to accept connections on")
	to := flag.String("to", "127.0.0.1:443", "address to relay them to")
	rtt := flag.Duration("rtt", 80*time.Millisecond, "round-trip time to add (half each way)")
	mbit := flag.Float64("mbit", 0, "bandwidth cap per direction and connection in Mbit/s (0: none)")
	flag.Parse()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("relaying %s -> %s with %v round trip, %v Mbit/s cap", *listen, *to, *rtt, *mbit)
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			u, err := net.Dial("tcp", *to)
			if err != nil {
				log.Print(err)
				c.Close()
				return
			}
			go relay(u, c, *rtt/2, *mbit)
			relay(c, u, *rtt/2, *mbit)
		}()
	}
}

// relay copies src to dst, holding each chunk for delay and pacing the
// stream to mbit.
func relay(dst, src net.Conn, delay time.Duration, mbit float64) {
	q := make(chan chunk, 1<<16)
	go func() {
		defer close(q)
		for {
			buf := make([]byte, 32<<10)
			n, err := src.Read(buf)
			if n > 0 {
				q <- chunk{time.Now(), buf[:n]}
			}
			if err != nil {
				return
			}
		}
	}()
	var next time.Time // when the link is free again
	for c := range q {
		at := c.at.Add(delay)
		if mbit > 0 {
			if next.After(at) {
				at = next
			}
			next = at.Add(time.Duration(float64(len(c.data)*8) / (mbit * 1e6) * float64(time.Second)))
		}
		time.Sleep(time.Until(at))
		if _, err := dst.Write(c.data); err != nil {
			break
		}
	}
	if tc, ok := dst.(*net.TCPConn); ok {
		tc.CloseWrite()
	} else {
		dst.Close()
	}
	io.Copy(io.Discard, src)
	src.Close()
}
