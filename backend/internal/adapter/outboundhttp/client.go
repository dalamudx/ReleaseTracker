package outboundhttp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/idna"
)

var (
	ErrRedirect = errors.New("outbound redirect rejected")
	ErrTLS      = errors.New("outbound TLS verification or handshake failed")
	ErrRefused  = errors.New("outbound connection refused")
	ErrNetwork  = errors.New("outbound connection failed")
	ErrProtocol = errors.New("outbound response invalid")
)

type Response struct {
	Status     int
	Body       []byte
	Truncated  bool
	RetryAfter string
}

type Client struct {
	Setting func(context.Context, string) (string, error)
	Lookup  func(context.Context, string, string) ([]netip.Addr, error)
	Dial    func(context.Context, string, string) (net.Conn, error)
	RootCAs *x509.CertPool
}

// Probe performs a single GET or HEAD. A fresh transport cannot reuse a connection approved under an old policy.
func (c Client) Probe(ctx context.Context, method, rawURL string, headers map[string]string, verify bool) (Response, error) {
	if method != "GET" && method != "HEAD" {
		return Response{}, ErrDestination
	}
	return c.do(ctx, method, rawURL, headers, nil, verify)
}

// PostJSON performs a single protected JSON POST using strict TLS verification and the shared address policy.
func (c Client) PostJSON(ctx context.Context, rawURL string, body []byte) (Response, error) {
	return c.do(ctx, "POST", rawURL, map[string]string{"Content-Type": "application/json"}, body, true)
}

func (c Client) do(ctx context.Context, method, rawURL string, headers map[string]string, reqBody []byte, verify bool) (Response, error) {
	var none Response
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	if len(rawURL) > 4096 || strings.ContainsAny(rawURL, "\r\n\x00") {
		return none, ErrDestination
	}
	u, e := url.Parse(rawURL)
	if e != nil || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return none, ErrDestination
	}
	host := strings.ToLower(strings.TrimRight(u.Hostname(), "."))
	if _, e := netip.ParseAddr(host); e != nil {
		host, e = idna.Lookup.ToASCII(host)
		if e != nil {
			return none, ErrDestination
		}
	}
	host = strings.TrimRight(host, ".")
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if s := u.Port(); s != "" {
		port, e = strconv.Atoi(s)
		if e != nil {
			return none, ErrDestination
		}
	}
	u.Host = host
	if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	if u.Scheme == "https" && port != 443 || u.Scheme == "http" && port != 80 {
		u.Host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, e := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if e != nil {
		return none, ErrDestination
	}
	if reqBody != nil {
		req.ContentLength = int64(len(reqBody))
	}
	for name, value := range headers {
		switch strings.ToLower(name) {
		case "host", "content-length", "transfer-encoding", "connection", "accept-encoding":
			return none, ErrDestination
		}
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return none, ErrDestination
		}
		wire := make([]byte, 0, len(value))
		for _, r := range value {
			if r > 255 {
				return none, ErrDestination
			}
			wire = append(wire, byte(r))
		}
		req.Header.Set(name, string(wire))
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Close = true
	lookup := c.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	addr, e := pinAddress(ctx, u.Scheme, host, port, verify, c.Setting, lookup)
	if e != nil {
		return none, e
	}
	pinned := net.JoinHostPort(addr.String(), strconv.Itoa(port))
	dial := c.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	tr := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32768,
		ResponseHeaderTimeout: 5 * time.Second, TLSHandshakeTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{ServerName: host, RootCAs: c.RootCAs, InsecureSkipVerify: !verify},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			conn, err := dial(ctx, network, pinned)
			if err != nil {
				return nil, err
			}
			return idleConn{conn}, nil
		},
	}
	defer tr.CloseIdleConnections()
	// RoundTrip never follows Location and does not use the process's proxy settings.
	resp, e := tr.RoundTrip(req)
	if e != nil {
		return none, requestError(ctx, e)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return none, ErrRedirect
	}
	if resp.StatusCode < 100 || resp.StatusCode > 599 {
		return none, ErrProtocol
	}
	const capBytes = 65536
	body, e := io.ReadAll(io.LimitReader(resp.Body, capBytes+1))
	if e != nil {
		return none, requestError(ctx, e)
	}
	return Response{
		Status:     resp.StatusCode,
		Body:       body[:min(len(body), capBytes)],
		Truncated:  len(body) > capBytes,
		RetryAfter: resp.Header.Get("Retry-After"),
	}, nil
}

// Bound each read and write even when the caller supplies a long overall observation budget.
type idleConn struct{ net.Conn }

func (c idleConn) Read(p []byte) (int, error) {
	if e := c.SetReadDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return 0, e
	}
	return c.Conn.Read(p)
}
func (c idleConn) Write(p []byte) (int, error) {
	if e := c.SetWriteDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return 0, e
	}
	return c.Conn.Write(p)
}
func requestError(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var timeout net.Error
	var cert *tls.CertificateVerificationError
	var alert tls.AlertError
	var record tls.RecordHeaderError
	var netErr *net.OpError
	switch {
	case errors.As(e, &timeout) && timeout.Timeout():
		return context.DeadlineExceeded
	case errors.As(e, &cert) || errors.As(e, &alert) || errors.As(e, &record):
		return ErrTLS
	case errors.Is(e, syscall.ECONNREFUSED) || errors.Is(e, syscall.ECONNRESET):
		return ErrRefused
	case errors.As(e, &netErr):
		return ErrNetwork
	default:
		return ErrProtocol
	}
}
