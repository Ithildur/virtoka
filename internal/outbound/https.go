// Package outbound provides the shared public-network trust boundary for
// HTTPS webhooks and HTTP(S) catalog fetches. It never uses environment
// proxies. Webhooks do not redirect; downloads allow a small, fully
// revalidated CDN chain.
package outbound

import (
	"bytes"
	"context"
	"crypto/tls"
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

// ErrDownloadNotFound means the download endpoint returned HTTP 404.
var ErrDownloadNotFound = errors.New("download object not found")

// Client performs bounded HTTPS requests after resolving the exact dial target.
type Client struct {
	http        *http.Client
	maximumBody int64
}

// Downloader performs one direct public HTTP(S) object fetch. The caller owns
// the destination and expected content digest. Redirects are bounded and
// revalidated; proxies, content decoding, and unbounded responses are unavailable.
type Downloader struct {
	http      *http.Client
	httpsOnly bool
}

// DownloadMetadata is the bounded, non-secret result of checking an object
// source. ContentLength is zero when the peer did not advertise one.
type DownloadMetadata struct {
	FinalURL      string
	Filename      string
	MediaType     string
	ContentLength int64
}

const maximumDownloadRedirects = 5

// NewClient constructs a direct-only client. Every DNS result is checked at
// dial time, preventing a validated hostname from rebinding to local networks.
func NewClient(timeout time.Duration, maximumBody int64) (*Client, error) {
	if timeout < time.Second || timeout > 30*time.Second || maximumBody < 1 || maximumBody > 1<<20 {
		return nil, fmt.Errorf("outbound HTTPS limits are invalid")
	}
	dialer := &publicDialer{resolver: net.DefaultResolver, timeout: timeout}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: timeout,
		TLSHandshakeTimeout:   timeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &Client{http: &http.Client{
		Transport: transport, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("outbound redirects are disabled")
		},
	}, maximumBody: maximumBody}, nil
}

// NewDownloader constructs a direct-only large-object client. The request
// context owns the total transfer deadline; timeout bounds DNS, connect,
// response headers, and TLS setup without imposing a size-dependent wall clock.
func NewDownloader(timeout time.Duration) (*Downloader, error) {
	return newDownloader(timeout, false)
}

// NewHTTPSDownloader constructs a downloader that rejects cleartext sources
// and redirect downgrades. It is the trust boundary for signed public metadata.
func NewHTTPSDownloader(timeout time.Duration) (*Downloader, error) {
	return newDownloader(timeout, true)
}

func newDownloader(timeout time.Duration, httpsOnly bool) (*Downloader, error) {
	if timeout < time.Second || timeout > 30*time.Second {
		return nil, fmt.Errorf("outbound download timeout is invalid")
	}
	dialer := &publicDialer{resolver: net.DefaultResolver, timeout: timeout}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   1,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: timeout,
		TLSHandshakeTimeout:   timeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	downloader := &Downloader{httpsOnly: httpsOnly}
	downloader.http = &http.Client{
		Transport:     transport,
		CheckRedirect: downloader.checkRedirect,
	}
	return downloader, nil
}

func (downloader *Downloader) checkRedirect(request *http.Request, via []*http.Request) error {
	if request == nil || request.URL == nil ||
		(request.Method != http.MethodGet && request.Method != http.MethodHead) ||
		len(via) == 0 || len(via) > maximumDownloadRedirects {
		return fmt.Errorf("outbound download redirect is invalid")
	}
	if _, err := downloader.validateURL(request.URL.String()); err != nil {
		return fmt.Errorf("outbound download redirect target is invalid")
	}
	// A source URL may contain a bearer query. Never disclose it through the
	// automatically generated Referer, and never forward ambient credentials.
	request.Header.Del("Authorization")
	request.Header.Del("Cookie")
	request.Header.Del("Proxy-Authorization")
	request.Header.Del("Referer")
	request.Header.Set("Accept-Encoding", "identity")
	return nil
}

// Head verifies that one public HTTP(S) source is reachable through a bounded,
// revalidated redirect chain. It returns only headers needed to identify the
// object; response bytes and source URLs are never included in errors.
func (downloader *Downloader) Head(ctx context.Context, target string) (DownloadMetadata, error) {
	canonical, err := downloader.validateURL(target)
	if err != nil {
		return DownloadMetadata{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, canonical, nil)
	if err != nil {
		return DownloadMetadata{}, fmt.Errorf("create outbound metadata request")
	}
	request.Header.Set("Accept-Encoding", "identity")
	response, err := downloader.http.Do(request)
	if err != nil {
		return DownloadMetadata{}, fmt.Errorf("outbound metadata request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return DownloadMetadata{}, fmt.Errorf("outbound peer rejected metadata request")
	}
	if response.Request == nil || response.Request.URL == nil {
		return DownloadMetadata{}, fmt.Errorf("outbound metadata response is invalid")
	}
	metadata := DownloadMetadata{FinalURL: response.Request.URL.String()}
	if response.ContentLength > 0 {
		metadata.ContentLength = response.ContentLength
	}
	if value := response.Header.Get("Content-Type"); value != "" {
		mediaType, _, parseErr := mime.ParseMediaType(value)
		if parseErr == nil {
			metadata.MediaType = strings.ToLower(mediaType)
		}
	}
	if value := response.Header.Get("Content-Disposition"); value != "" {
		_, parameters, parseErr := mime.ParseMediaType(value)
		if parseErr == nil {
			filename := parameters["filename"]
			if filename != "" && len(filename) <= 255 && !strings.ContainsAny(filename, "/\\\x00\r\n") {
				metadata.Filename = filename
			}
		}
	}
	return metadata, nil
}

// Download copies exactly one non-empty 200 response within maximum bytes.
// It returns no remote body or URL in errors so bearer query strings cannot
// leak into a Node journal or log.
func (downloader *Downloader) Download(ctx context.Context, target string, destination io.Writer, maximum int64) (int64, error) {
	if destination == nil || maximum < 1 {
		return 0, fmt.Errorf("outbound download contract is invalid")
	}
	canonical, err := downloader.validateURL(target)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, canonical, nil)
	if err != nil {
		return 0, fmt.Errorf("create outbound download request")
	}
	request.Header.Set("Accept-Encoding", "identity")
	response, err := downloader.http.Do(request)
	if err != nil {
		return 0, fmt.Errorf("outbound download failed")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return 0, ErrDownloadNotFound
	}
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("outbound peer rejected download")
	}
	if response.Header.Get("Content-Encoding") != "" {
		return 0, fmt.Errorf("outbound download used content encoding")
	}
	if response.ContentLength == 0 || response.ContentLength > maximum {
		return 0, fmt.Errorf("outbound download size is invalid")
	}
	written, err := io.Copy(destination, io.LimitReader(response.Body, maximum+1))
	if err != nil {
		return 0, fmt.Errorf("outbound download failed")
	}
	if written == 0 || written > maximum || response.ContentLength >= 0 && written != response.ContentLength {
		return 0, fmt.Errorf("outbound download length differs")
	}
	return written, nil
}

func (downloader *Downloader) validateURL(target string) (string, error) {
	if downloader.httpsOnly {
		return ValidatePublicHTTPSURL(target)
	}
	return ValidatePublicDownloadURL(target)
}

// ValidatePublicHTTPSURL performs the stable syntax check. DNS/IP policy is
// repeated by the dialer for every connection.
func ValidatePublicHTTPSURL(raw string) (string, error) {
	return validatePublicURL(raw, false)
}

// ValidatePublicDownloadURL accepts public HTTP and HTTPS sources. DNS/IP
// policy is repeated by the dialer for every connection.
func ValidatePublicDownloadURL(raw string) (string, error) {
	return validatePublicURL(raw, true)
}

func validatePublicURL(raw string, allowHTTP bool) (string, error) {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\x00\r\n") {
		return "", fmt.Errorf("URL is invalid")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("URL is invalid")
	}
	validScheme := parsed.Scheme == "https" || allowHTTP && parsed.Scheme == "http"
	if !validScheme || parsed.Host == "" || parsed.User != nil ||
		parsed.Fragment != "" || parsed.Opaque != "" {
		return "", fmt.Errorf("only an absolute public HTTP(S) URL without credentials or fragment is allowed")
	}
	hostname := parsed.Hostname()
	if hostname == "" || len(hostname) > 253 || strings.EqualFold(hostname, "localhost") {
		return "", fmt.Errorf("URL hostname is invalid")
	}
	if address, err := netip.ParseAddr(hostname); err == nil {
		if !publicAddress(address.Unmap()) {
			return "", fmt.Errorf("URL target address is not public")
		}
	} else {
		for _, character := range hostname {
			if character != '.' && character != '-' &&
				(character < '0' || character > '9') &&
				(character < 'A' || character > 'Z') &&
				(character < 'a' || character > 'z') {
				return "", fmt.Errorf("URL hostname must use ASCII DNS form")
			}
		}
		if strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
			return "", fmt.Errorf("URL hostname is invalid")
		}
	}
	if port := parsed.Port(); port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return "", fmt.Errorf("URL port is invalid")
		}
	}
	return parsed.String(), nil
}

// Post sends one bounded body and returns only status plus a fixed local error.
// Remote response bytes are consumed within the cap but never returned.
func (client *Client) Post(ctx context.Context, target string, headers http.Header, body []byte) (int, error) {
	canonical, err := ValidatePublicHTTPSURL(target)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, canonical, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("create outbound request")
	}
	request.Header = headers.Clone()
	response, err := client.http.Do(request)
	if err != nil {
		return 0, fmt.Errorf("outbound HTTPS request failed")
	}
	defer response.Body.Close()
	read, err := io.Copy(io.Discard, io.LimitReader(response.Body, client.maximumBody+1))
	if err != nil {
		return response.StatusCode, fmt.Errorf("outbound HTTPS response failed")
	}
	if read > client.maximumBody {
		return response.StatusCode, fmt.Errorf("outbound HTTPS response exceeded limit")
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return response.StatusCode, fmt.Errorf("outbound HTTPS peer rejected request")
	}
	return response.StatusCode, nil
}

type publicDialer struct {
	resolver *net.Resolver
	timeout  time.Duration
}

func (dialer *publicDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialer.timeout)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("outbound dial target is invalid")
	}
	var addresses []netip.Addr
	if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
		addresses = []netip.Addr{parsed.Unmap()}
	} else {
		addresses, err = dialer.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(addresses) == 0 || len(addresses) > 32 {
			return nil, fmt.Errorf("outbound hostname resolution failed")
		}
	}
	for index := range addresses {
		addresses[index] = addresses[index].Unmap()
		if !publicAddress(addresses[index]) {
			return nil, fmt.Errorf("outbound hostname resolved to a forbidden address")
		}
	}
	connection, err := (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext(
		ctx, network, net.JoinHostPort(addresses[0].String(), port))
	if err != nil {
		return nil, fmt.Errorf("outbound connection failed")
	}
	return connection, nil
}

func publicAddress(address netip.Addr) bool {
	if !address.IsValid() || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() ||
		address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	for _, prefix := range forbiddenPublicPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

var forbiddenPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001:db8::/32"),
}
