package server

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/felixge/httpsnoop"
)

type accessLogKey struct{}

type accessLog struct {
	started                                                                     time.Time
	remoteAddr, remoteUser, request, host, path, referer, userAgent, reqID, ja4 string
	headerLength                                                                int64
	requestBytes                                                                atomic.Int64
	backend, upstreamName                                                       string
	mu                                                                          sync.Mutex
	upstreamStart, upstreamEnd                                                  time.Time
	upstreamAddr                                                                string
	upstreamStatus                                                              int
	upstreamBytes                                                               atomic.Int64
}

func newAccessLog(r *http.Request, id, ja4 string) *accessLog {
	addr, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		addr = r.RemoteAddr
	}
	user, _, _ := r.BasicAuth()
	uri := r.RequestURI
	if uri == "" {
		uri = r.URL.RequestURI()
	}
	// RequestURI can be an absolute URI in synthetic requests and forward proxies.
	// Preserve what the client supplied, as nginx's $request does.
	a := &accessLog{started: time.Now(), remoteAddr: addr, remoteUser: user,
		request: r.Method + " " + uri + " " + r.Proto, host: r.Host, path: r.URL.Path,
		referer: r.Referer(), userAgent: r.UserAgent(), reqID: id, ja4: ja4}
	// Go exposes parsed headers, not wire sizes. Estimate an HTTP/1-style header
	// block and count only body bytes actually read; never buffer or drain it.
	a.headerLength = int64(len(a.request) + 2 + len("Host: ") + len(r.Host) + 2 + 2)
	for name, values := range r.Header {
		for _, value := range values {
			a.headerLength += int64(len(name) + 2 + len(value) + 2)
		}
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &accessBody{ReadCloser: r.Body, bytes: &a.requestBytes}
	}
	return a
}

type accessBody struct {
	io.ReadCloser
	bytes *atomic.Int64
	done  func()
}

func (b *accessBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.bytes.Add(int64(n))
	if err != nil && b.done != nil {
		b.done()
	}
	return n, err
}
func (b *accessBody) Close() error {
	err := b.ReadCloser.Close()
	if b.done != nil {
		b.done()
	}
	return err
}

func accessLogFrom(r *http.Request) *accessLog {
	a, _ := r.Context().Value(accessLogKey{}).(*accessLog)
	return a
}

func (a *accessLog) traceUpstream(r *http.Request) *http.Request {
	a.mu.Lock()
	a.upstreamStart = time.Now()
	a.mu.Unlock()
	return r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			a.mu.Lock()
			a.upstreamAddr = info.Conn.RemoteAddr().String()
			a.mu.Unlock()
		},
	}))
}
func (a *accessLog) endUpstream() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upstreamEnd.IsZero() {
		a.upstreamEnd = time.Now()
	}
}
func observeUpstreamResponse(resp *http.Response) error {
	a := accessLogFrom(resp.Request)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	a.upstreamStatus = resp.StatusCode
	a.mu.Unlock()
	// The reverse proxy needs io.ReadWriteCloser for protocol upgrades. Leave
	// the upgraded stream intact; its traffic is not an HTTP response body.
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body = &accessBody{ReadCloser: resp.Body, bytes: &a.upstreamBytes, done: a.endUpstream}
	}
	return nil
}

// observeResponse retains exactly the optional interfaces of the original
// writer, including Flusher, Hijacker, Pusher, and ReaderFrom.
func observeResponse(w http.ResponseWriter, code *int, bytes *int64, hijacked *bool) http.ResponseWriter {
	implicit := func() {
		if *code == 0 {
			*code = http.StatusOK
		}
	}
	return httpsnoop.Wrap(w, httpsnoop.Hooks{
		Hijack: func(next httpsnoop.HijackFunc) httpsnoop.HijackFunc {
			return func() (net.Conn, *bufio.ReadWriter, error) {
				conn, rw, err := next()
				if err == nil {
					*hijacked = true
				}
				return conn, rw, err
			}
		},
		WriteHeader: func(next httpsnoop.WriteHeaderFunc) httpsnoop.WriteHeaderFunc {
			return func(status int) {
				next(status)
				if *code == 0 && (status >= 200 || status == 101) {
					*code = status
				}
			}
		},
		Write: func(next httpsnoop.WriteFunc) httpsnoop.WriteFunc {
			return func(p []byte) (int, error) {
				implicit()
				n, err := next(p)
				*bytes += int64(n)
				return n, err
			}
		},
		ReadFrom: func(next httpsnoop.ReadFromFunc) httpsnoop.ReadFromFunc {
			return func(r io.Reader) (int64, error) {
				implicit()
				n, err := next(r)
				*bytes += n
				return n, err
			}
		},
		Flush: func(next httpsnoop.FlushFunc) httpsnoop.FlushFunc { return func() { implicit(); next() } },
	})
}

func (a *accessLog) log(ctx context.Context, status int, bytes int64, completed, hijacked bool) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if status == 0 && hijacked && a.upstreamStatus == 101 {
		status = 101
	}
	if status == 0 {
		status = 200
		if !completed {
			status = 500
			if ctx.Err() != nil {
				status = 499
			}
		}
	}
	var upstreamStatus, upstreamLength, upstreamTime any
	if !a.upstreamStart.IsZero() {
		end := a.upstreamEnd
		if end.IsZero() {
			end = now
		}
		upstreamTime = end.Sub(a.upstreamStart).Seconds()
		upstreamLength = a.upstreamBytes.Load()
	}
	if a.upstreamStatus != 0 {
		upstreamStatus = a.upstreamStatus
	}
	slog.InfoContext(ctx, "request",
		"remote_addr", a.remoteAddr, "remote_user", a.remoteUser, "time_local", now.Format("02/Jan/2006:15:04:05 -0700"),
		"request", a.request, "status", status, "body_bytes_sent", bytes,
		"http_referer", a.referer, "http_user_agent", a.userAgent,
		"request_length", a.headerLength+a.requestBytes.Load(), "request_length_estimated", true,
		"request_body_bytes", a.requestBytes.Load(), "request_time", now.Sub(a.started).Seconds(),
		"proxy_upstream_name", a.upstreamName, "proxy_alternative_upstream_name", "",
		"upstream_addr", a.upstreamAddr, "upstream_response_length", upstreamLength,
		"upstream_response_time", upstreamTime, "upstream_status", upstreamStatus,
		"req_id", a.reqID, "host", a.host, "path", a.path, "backend", a.backend, "ja4", a.ja4, "request_complete", completed)
}

func upstreamName(namespace, service, name string, number int32) string {
	if name == "" {
		name = strconv.Itoa(int(number))
	}
	return namespace + "-" + service + "-" + name
}
