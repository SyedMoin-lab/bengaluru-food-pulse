package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	imageProxyTimeout = 10 * time.Second
	maxImageRedirects = 3
)

// policyError is a request the proxy refuses (403) before or instead of
// contacting the host.
type policyError struct{ msg string }

func (e *policyError) Error() string { return e.msg }

// redditHost reports whether host belongs to a Reddit-owned domain.
func redditHost(host string) bool {
	for _, d := range []string{"redd.it", "reddit.com", "redditmedia.com", "redditstatic.com"} {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// checkImageURL validates scheme and host against the allowlist. Matching is
// by DNS label: host equals a suffix or ends with "."+suffix, so
// evilfbcdn.net does not match fbcdn.net. Reddit hosts are refused unless
// image_proxy.allow_reddit_hosts is true.
func (s *Server) checkImageURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return &policyError{"only http and https image URLs are allowed"}
	}
	if u.User != nil {
		return &policyError{"URLs with credentials are not allowed"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return &policyError{"URL has no host"}
	}
	if redditHost(host) && !s.Cfg.ImageProxy.AllowRedditHosts {
		return &policyError{"Reddit image hosts are disabled (image_proxy.allow_reddit_hosts is false): this server never contacts Reddit domains"}
	}
	for _, suf := range s.Cfg.ImageProxy.AllowedHostSuffixes {
		suf = strings.Trim(strings.ToLower(strings.TrimSpace(suf)), ".")
		if suf != "" && (host == suf || strings.HasSuffix(host, "."+suf)) {
			return nil
		}
	}
	return &policyError{"host " + host + " is not on the image proxy allowlist"}
}

// publicAddr reports whether ip is a public unicast address.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return false
		}
	}
	return true
}

// imageClient dials only resolved public addresses (the resolved IP is the
// one dialled, so DNS rebinding cannot swap it) and re-validates every
// redirect. Environment proxies are ignored.
func (s *Server) imageClient() *http.Client {
	lookup := s.imageLookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var ips []net.IPAddr
			if ip, err := netip.ParseAddr(host); err == nil {
				ips = []net.IPAddr{{IP: ip.AsSlice()}}
			} else if ips, err = lookup(ctx, host); err != nil {
				return nil, err
			}
			var lastErr error = &policyError{"host " + host + " resolves only to private or reserved addresses"}
			for _, ia := range ips {
				ip, ok := netip.AddrFromSlice(ia.IP)
				if !ok {
					continue
				}
				if !publicAddr(ip) && !(s.allowLoopback && ip.Unmap().IsLoopback()) {
					continue
				}
				c, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return c, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: imageProxyTimeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   imageProxyTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxImageRedirects {
				return &policyError{"too many redirects"}
			}
			return s.checkImageURL(req.URL)
		},
	}
}

// GET /api/image-proxy?u=<image URL>: fetch an allowlisted image and pass it
// through with its Content-Type and Cache-Control.
func (s *Server) handleImageProxy(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("u")
	u, err := url.Parse(raw)
	if raw == "" || err != nil || !u.IsAbs() {
		writeError(w, http.StatusBadRequest, "u must be an absolute http(s) image URL")
		return
	}
	if err := s.checkImageURL(u); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	maxBytes := s.Cfg.ImageProxy.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 5 << 20
	}
	ctx, cancel := context.WithTimeout(r.Context(), imageProxyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid URL")
		return
	}
	req.Header.Set("Accept", "image/*")
	req.Header.Set("User-Agent", "food-pulse-image-proxy/1")
	resp, err := s.imageClient().Do(req)
	if err != nil {
		var pe *policyError
		if errors.As(err, &pe) {
			writeError(w, http.StatusForbidden, pe.msg)
			return
		}
		s.Log.Warn("image proxy fetch failed", "host", u.Hostname(), "err", err)
		writeError(w, http.StatusBadGateway, "could not fetch image")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("upstream answered %d", resp.StatusCode))
		return
	}
	ct := resp.Header.Get("Content-Type")
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.HasPrefix(mt, "image/") {
		writeError(w, http.StatusBadGateway, "upstream content is not an image")
		return
	}
	if resp.ContentLength > maxBytes {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("image is larger than %d bytes", maxBytes))
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not read image")
		return
	}
	if int64(len(body)) > maxBytes {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("image is larger than %d bytes", maxBytes))
		return
	}
	if sniff := http.DetectContentType(body); !strings.HasPrefix(sniff, "image/") {
		writeError(w, http.StatusBadGateway, "upstream content is not an image (sniffed "+sniff+")")
		return
	}
	h := w.Header()
	h.Set("Content-Type", mt)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	if cc := resp.Header.Get("Cache-Control"); cc != "" {
		h.Set("Cache-Control", cc)
	} else {
		h.Set("Cache-Control", "public, max-age=86400")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
