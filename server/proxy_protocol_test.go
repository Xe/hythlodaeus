package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestProxyProtocol(t *testing.T) {
	for _, secure := range []bool{false, true} {
		for _, tc := range []struct {
			name    string
			enabled bool
			header  string
			wantOK  bool
		}{
			{"disabled direct", false, "", true},
			{"v1", true, "PROXY TCP4 192.0.2.10 192.0.2.20 12345 443\r\n", true},
			{"v2", true, proxyV2Header(), true},
			{"required", true, "", false},
			{"malformed", true, "PROXY TCP4 invalid 192.0.2.20 12345 443\r\n", false},
			{"disabled header", false, proxyV2Header(), false},
		} {
			t.Run(fmt.Sprintf("tls=%t/%s", secure, tc.name), func(t *testing.T) {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				s := New(WithProxyProtocol(tc.enabled))
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fmt.Fprint(w, r.Header.Get("X-Forwarded-For"))
				}))
				defer upstream.Close()
				target, err := url.Parse(upstream.URL)
				if err != nil {
					t.Fatal(err)
				}
				proxy := newBackendProxy(target, nil)
				srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Test-Remote-Addr", r.RemoteAddr)
					proxy.handler.ServeHTTP(w, r)
				})}
				if secure {
					certServer := httptest.NewTLSServer(http.NotFoundHandler())
					srv.TLSConfig = certServer.TLS.Clone()
					certServer.Close()
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() { done <- s.serveIngress(ctx, srv, ln) }()
				t.Cleanup(func() {
					cancel()
					if err := <-done; err != nil {
						t.Error(err)
					}
				})
				conn, err := net.Dial("tcp", ln.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				wantAddr := conn.LocalAddr().String()
				if tc.enabled {
					wantAddr = "192.0.2.10:12345"
				}
				if _, err := io.WriteString(conn, tc.header); err != nil {
					t.Fatal(err)
				}
				if secure {
					client := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
					if err := client.Handshake(); err != nil {
						if tc.wantOK {
							t.Fatal(err)
						}
						return
					}
					conn = client
				}
				_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: example.test\r\nConnection: close\r\n\r\n")
				if err != nil {
					if tc.wantOK {
						t.Fatal(err)
					}
					return
				}
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					if tc.wantOK {
						t.Fatal(err)
					}
					return
				}
				defer resp.Body.Close()
				if !tc.wantOK {
					if resp.StatusCode == http.StatusOK {
						t.Fatal("unexpected accepted request")
					}
					return
				}
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				if got := resp.Header.Get("Test-Remote-Addr"); got != wantAddr {
					t.Fatalf("remote address = %q, want %q", got, wantAddr)
				}
				wantIP, _, err := net.SplitHostPort(wantAddr)
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != wantIP {
					t.Fatalf("backend X-Forwarded-For = %q, want %q", body, wantIP)
				}
			})
		}
	}
}

// Encode the same TCP/IPv4 v2 header that ingressd sends, independently of the parser.
func proxyV2Header() string {
	b := []byte("\r\n\r\n\x00\r\nQUIT\n\x21\x11\x00\x0c")
	b = append(b, 192, 0, 2, 10, 192, 0, 2, 20)
	b = binary.BigEndian.AppendUint16(b, 12345)
	b = binary.BigEndian.AppendUint16(b, 443)
	return string(b)
}
