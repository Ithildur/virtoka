package nodepair

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

const maximumResponseBytes = 64 << 10

// Client exchanges a short-lived code for one exact Node control identity.
// Redirects are never followed because they could disclose the pairing code.
type Client struct {
	origin string
	http   *http.Client
}

// NewClient accepts only an exact HTTPS origin and uses the system trust store.
func NewClient(origin string) (*Client, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("Panel pairing origin must be an exact HTTPS origin")
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default HTTP transport is unavailable")
	}
	transport := base.Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS13}
	return &Client{origin: origin, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// WithTrustedCertificate returns a client pinned to an explicitly accepted HTTPS
// certificate. The exception is local to this client and never follows redirects.
func (client *Client) WithTrustedCertificate(certificate *x509.Certificate) *Client {
	fingerprint := sha256.Sum256(certificate.Raw)
	transport := client.http.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS13,
		// The operator accepted this exact certificate, including its verification errors.
		InsecureSkipVerify: true,
		VerifyConnection: func(connection tls.ConnectionState) error {
			if len(connection.PeerCertificates) == 0 || sha256.Sum256(connection.PeerCertificates[0].Raw) != fingerprint {
				return fmt.Errorf("Panel HTTPS certificate differs from the trusted certificate")
			}
			return nil
		},
	}
	httpClient := *client.http
	httpClient.Transport = transport
	return &Client{origin: client.origin, http: &httpClient}
}

// Identity exchanges one code-authorized CSR without sending a private key.
func (client *Client) Identity(ctx context.Context, input IdentityRequest) (Identity, error) {
	var identity Identity
	if err := client.request(ctx, http.MethodPut, "/api/v1/node-pairing/identity", input, &identity); err != nil {
		return Identity{}, err
	}
	if len(identity.Certificate) == 0 || identity.Fingerprint == "" ||
		identity.KeyFingerprint == "" || identity.ExpiresAt.IsZero() {
		return Identity{}, fmt.Errorf("Panel returned an invalid pairing identity")
	}
	return identity, nil
}

// Complete asks Panel to verify the exact outbound mTLS lane.
func (client *Client) Complete(ctx context.Context, input Completion) error {
	return client.request(ctx, http.MethodPut, "/api/v1/node-pairing/completion", input, nil)
}

func (client *Client) request(ctx context.Context, method, path string, input, output any) error {
	raw, err := json.Marshal(input)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, method, client.origin+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := client.http.Do(request)
	if err != nil {
		return fmt.Errorf("contact Panel pairing endpoint: %w", err)
	}
	defer response.Body.Close()
	limited := io.LimitReader(response.Body, maximumResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("read Panel pairing response: %w", err)
	}
	if len(body) > maximumResponseBytes {
		return fmt.Errorf("Panel pairing response exceeds the size limit")
	}
	if response.StatusCode == http.StatusNotFound {
		return fmt.Errorf("Panel pairing is closed, expired, or the code is invalid")
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Panel pairing request failed with HTTP %d", response.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return fmt.Errorf("Panel pairing response is not JSON")
	}
	if output == nil {
		if len(strings.TrimSpace(string(body))) == 0 {
			return fmt.Errorf("Panel pairing completion response is empty")
		}
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return fmt.Errorf("decode Panel pairing response: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("Panel pairing response contains trailing data")
	}
	return nil
}
