// Package sshruntime authenticates only an explicitly bound target and, optionally, one separately pinned proxy. No ambient SSH agent, config or host key learning.
package sshruntime

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"golang.org/x/crypto/ssh"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var ErrConfig = errors.New("invalid_ssh_configuration")
var ErrPinRequired = errors.New("host_key_confirmation_required")
var ErrPinMismatch = errors.New("host_key_mismatch")
var ErrAuth = errors.New("ssh_authentication_or_connection_failed")
var ErrProxy = errors.New("invalid_ssh_proxy_binding")

type Peer struct {
	address      string
	cfg          ssh.ClientConfig
	timeout      time.Duration
	writeTimeout time.Duration
	id, proxy    int64
	allow        bool
}

func (Peer) String() string     { return "SSH peer (private configuration omitted)" }
func (p Peer) GoString() string { return p.String() }
func number(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, e := n.Int64()
		return i, e == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}
func prepare(m runtimeconn.Material) (Peer, error) {
	var p Peer
	if m.Kind != "ssh" || m.ID <= 0 || m.CredentialID == nil || *m.CredentialID <= 0 {
		return p, ErrConfig
	}
	for k := range m.Config {
		switch k {
		case "host", "port", "username", "host_key", "proxy_connection_id", "allow_proxy", "operation_policy":
		default:
			return p, ErrConfig
		}
	}
	clean := func(key string) string {
		s, _ := m.Config[key].(string)
		if s == "" || utf8.RuneCountInString(s) > 255 || strings.IndexFunc(s, func(r rune) bool { return r < 32 || unicode.IsSpace(r) }) >= 0 {
			return ""
		}
		return s
	}
	host, user := clean("host"), clean("username")
	if host == "" || user == "" || strings.ContainsAny(host, "/[]@") || strings.HasPrefix(host, "-") {
		return p, ErrConfig
	}
	port := int64(22)
	if v, ok := m.Config["port"]; ok {
		var valid bool
		port, valid = number(v)
		if !valid || port < 1 || port > 65535 {
			return p, ErrConfig
		}
	}
	p.id = m.ID
	if v := m.Config["proxy_connection_id"]; v != nil {
		var ok bool
		p.proxy, ok = number(v)
		if !ok || p.proxy <= 0 || p.proxy == m.ID {
			return Peer{}, ErrProxy
		}
	}
	if v, ok := m.Config["allow_proxy"]; ok {
		var valid bool
		p.allow, valid = v.(bool)
		if !valid || p.allow && p.proxy != 0 {
			return Peer{}, ErrProxy
		}
	}
	keyText, _ := m.Config["host_key"].(string)
	keyText = strings.TrimSpace(keyText)
	if keyText == "" {
		return Peer{}, ErrPinRequired
	}
	if len(keyText) > 16384 || strings.ContainsAny(keyText, "\r\n") || strings.Contains(keyText, "PRIVATE") {
		return Peer{}, ErrConfig
	}
	pub, _, opts, rest, e := ssh.ParseAuthorizedKey([]byte(keyText))
	if e != nil || len(opts) > 0 || len(rest) > 0 {
		return Peer{}, ErrConfig
	}
	var method ssh.AuthMethod
	for k, v := range m.Secrets {
		switch k {
		case "auth_method", "password", "private_key", "passphrase":
		default:
			return Peer{}, ErrConfig
		}
		s, ok := v.(string)
		if !ok || len(s) > 65536 {
			return Peer{}, ErrConfig
		}
	}
	switch m.Secrets["auth_method"] {
	case "password":
		pw, _ := m.Secrets["password"].(string)
		if pw == "" {
			return Peer{}, ErrConfig
		}
		method = ssh.Password(pw)
	case "private_key":
		raw, _ := m.Secrets["private_key"].(string)
		pass, _ := m.Secrets["passphrase"].(string)
		var signer ssh.Signer
		if pass == "" {
			signer, e = ssh.ParsePrivateKey([]byte(raw))
		} else {
			signer, e = ssh.ParsePrivateKeyWithPassphrase([]byte(raw), []byte(pass))
		}
		if e != nil {
			return Peer{}, ErrConfig
		}
		method = ssh.PublicKeys(signer)
	default:
		return Peer{}, ErrConfig
	}
	p.address = net.JoinHostPort(host, strconv.FormatInt(port, 10))
	p.timeout = 20 * time.Second
	p.writeTimeout = 90 * time.Second
	if policy, ok := m.Config["operation_policy"].(map[string]any); ok {
		if v, ok := policy["write_timeout_seconds"]; ok {
			sec, valid := number(v)
			if !valid || sec < 1 || sec > 600 {
				return Peer{}, ErrConfig
			}
			p.writeTimeout = time.Duration(sec) * time.Second
		}
		if v, ok := policy["read_timeout_seconds"]; ok {
			sec, valid := number(v)
			if !valid || sec < 1 || sec > 600 {
				return Peer{}, ErrConfig
			}
			p.timeout = time.Duration(sec) * time.Second
		}
	}
	pin := pub.Marshal()
	p.cfg = ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{method}, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if subtle.ConstantTimeCompare(pin, key.Marshal()) != 1 {
			return ErrPinMismatch
		}
		return nil
	}}
	return p, nil
}

type Connection struct {
	target, jump *ssh.Client
	readTimeout  time.Duration
	writeTimeout time.Duration
}

func (*Connection) String() string { return "bound SSH connection" }
func (c *Connection) Close() error {
	e := c.target.Close()
	if c.jump != nil {
		_ = c.jump.Close()
	}
	return e
}
func dial(ctx context.Context, p Peer, connect func(context.Context, string, string) (net.Conn, error)) (*ssh.Client, error) {
	bounded, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	raw, e := connect(bounded, "tcp", p.address)
	if e != nil {
		if bounded.Err() != nil {
			return nil, bounded.Err()
		}
		return nil, ErrAuth
	}
	stop := context.AfterFunc(bounded, func() { raw.Close() })
	wire, channels, requests, e := ssh.NewClientConn(raw, p.address, &p.cfg)
	stopped := stop()
	if e != nil || !stopped || bounded.Err() != nil {
		raw.Close()
		if bounded.Err() != nil {
			return nil, bounded.Err()
		}
		if errors.Is(e, ErrPinMismatch) {
			return nil, ErrPinMismatch
		}
		return nil, ErrAuth
	}
	return ssh.NewClient(wire, channels, requests), nil
}
func Connect(ctx context.Context, target runtimeconn.Material, proxy *runtimeconn.Material) (*Connection, error) {
	t, e := prepare(target)
	if e != nil {
		return nil, e
	}
	if (t.proxy != 0) != (proxy != nil) {
		return nil, ErrProxy
	}
	connect := (&net.Dialer{}).DialContext
	var jump *ssh.Client
	if proxy != nil {
		p, e := prepare(*proxy)
		if e != nil {
			return nil, e
		}
		if p.id != t.proxy || p.id == t.id || p.proxy != 0 || !p.allow {
			return nil, ErrProxy
		}
		jump, e = dial(ctx, p, connect)
		if e != nil {
			return nil, e
		}
		connect = jump.DialContext
	}
	client, e := dial(ctx, t, connect)
	if e != nil {
		if jump != nil {
			jump.Close()
		}
		return nil, e
	}
	return &Connection{target: client, jump: jump, readTimeout: t.timeout, writeTimeout: t.writeTimeout}, nil
}
