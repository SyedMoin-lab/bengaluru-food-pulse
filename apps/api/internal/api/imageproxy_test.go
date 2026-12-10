package api

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"food-pulse/api/internal/config"
)

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), make([]byte, 64)...)

type proxyEnv struct {
	ts      *httptest.Server
	srv     *Server
	lookups atomic.Int64
	origin  *httptest.Server
}

func newProxyEnv(t *testing.T, mut func(*config.Config)) *proxyEnv {
	t.Helper()
	pe := &proxyEnv{}
	pe.origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=600")
			_, _ = w.Write(pngBytes)
		case "/lying.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("<html><script>alert(1)</script></html>"))
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html></html>"))
		case "/redirect-evil":
			http.Redirect(w, r, "http://evil.example/x.png", http.StatusFound)
		case "/redirect-ok":
			http.Redirect(w, r, "/ok.png", http.StatusFound)
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(pe.origin.Close)
	cfg := config.Default()
	if mut != nil {
		mut(&cfg)
	}
	pe.srv = &Server{Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), allowLoopback: true,
		imageLookup: func(context.Context, string) ([]net.IPAddr, error) {
			pe.lookups.Add(1)
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}}
	pe.ts = httptest.NewServer(pe.srv.Handler())
	t.Cleanup(pe.ts.Close)
	return pe
}

// get fetches the proxy for host + path on the origin's port.
func (pe *proxyEnv) get(t *testing.T, host, path string) (*http.Response, string) {
	t.Helper()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(pe.origin.URL, "http://"))
	target := "http://" + host + ":" + port + path
	resp, err := http.Get(pe.ts.URL + "/api/image-proxy?u=" + url.QueryEscape(target))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestImageProxyRules(t *testing.T) {
	pe := newProxyEnv(t, nil)

	resp, body := pe.get(t, "i.ytimg.com", "/ok.png")
	if resp.StatusCode != 200 || body != string(pngBytes) || resp.Header.Get("Content-Type") != "image/png" ||
		resp.Header.Get("Cache-Control") != "public, max-age=600" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("ok: %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := pe.get(t, "scontent.cdninstagram.com", "/redirect-ok"); resp.StatusCode != 200 {
		t.Fatalf("allowed redirect: %d", resp.StatusCode)
	}

	before := pe.lookups.Load()
	for _, c := range []struct {
		host, path string
		status     int
		msg        string
	}{
		{"i.redd.it", "/ok.png", 403, "Reddit image hosts are disabled"},
		{"preview.redd.it", "/ok.png", 403, "Reddit image hosts are disabled"},
		{"evilfbcdn.net", "/ok.png", 403, "not on the image proxy allowlist"},
		{"fbcdn.net.evil.example", "/ok.png", 403, "not on the image proxy allowlist"},
		{"example.com", "/ok.png", 403, "not on the image proxy allowlist"},
	} {
		resp, body := pe.get(t, c.host, c.path)
		if resp.StatusCode != c.status || !strings.Contains(body, c.msg) {
			t.Fatalf("%s%s: %d %s", c.host, c.path, resp.StatusCode, body)
		}
	}
	if pe.lookups.Load() != before {
		t.Fatal("refused hosts caused DNS lookups")
	}

	for _, c := range []struct {
		host, path string
		status     int
		msg        string
	}{
		{"i.ytimg.com", "/redirect-evil", 403, "not on the image proxy allowlist"},
		{"i.ytimg.com", "/lying.png", 502, "not an image"},
		{"i.ytimg.com", "/page", 502, "not an image"},
		{"i.ytimg.com", "/svg", 502, "not an image"},
		{"i.ytimg.com", "/missing", 502, "upstream answered 404"},
	} {
		resp, body := pe.get(t, c.host, c.path)
		if resp.StatusCode != c.status || !strings.Contains(body, c.msg) {
			t.Fatalf("%s%s: %d %s", c.host, c.path, resp.StatusCode, body)
		}
	}

	for _, u := range []string{"", "ftp://i.ytimg.com/x.png", "/relative.png", "http://user:pw@i.ytimg.com/x.png"} {
		resp, err := http.Get(pe.ts.URL + "/api/image-proxy?u=" + url.QueryEscape(u))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 && resp.StatusCode != 403 {
			t.Fatalf("%q: %d", u, resp.StatusCode)
		}
	}
}

func TestImageProxyPrivateAddressAndSize(t *testing.T) {
	pe := newProxyEnv(t, nil)
	pe.srv.allowLoopback = false // the resolver answers 127.0.0.1: must be refused
	if resp, body := pe.get(t, "i.ytimg.com", "/ok.png"); resp.StatusCode != 403 || !strings.Contains(body, "private or reserved") {
		t.Fatalf("loopback: %d %s", resp.StatusCode, body)
	}

	small := newProxyEnv(t, func(c *config.Config) { c.ImageProxy.MaxBytes = 32 })
	if resp, body := small.get(t, "i.ytimg.com", "/ok.png"); resp.StatusCode != 502 || !strings.Contains(body, "larger than 32 bytes") {
		t.Fatalf("too large: %d %s", resp.StatusCode, body)
	}

	reddit := newProxyEnv(t, func(c *config.Config) { c.ImageProxy.AllowRedditHosts = true })
	if resp, _ := reddit.get(t, "i.redd.it", "/ok.png"); resp.StatusCode != 200 {
		t.Fatalf("reddit allowed: %d", resp.StatusCode)
	}
}

func TestPublicAddr(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::1": false, "fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false,
	} {
		if got := publicAddr(mustAddr(t, ip)); got != want {
			t.Errorf("%s: got %v want %v", ip, got, want)
		}
	}
}

func mustAddr(t *testing.T, s string) netip.Addr {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
