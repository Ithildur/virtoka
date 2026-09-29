// Package reversedns owns the narrow RFC 2136 update boundary. It accepts one
// already-authorized PTR fact and never discovers zones or credentials.
package reversedns

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/miekg/dns"
)

type Updater interface {
	SetPTR(context.Context, domain.ReverseDNSRuntime, netip.Addr, string) error
	DeletePTR(context.Context, domain.ReverseDNSRuntime, netip.Addr) error
}

type RFC2136 struct{}

func (RFC2136) SetPTR(ctx context.Context, runtime domain.ReverseDNSRuntime,
	address netip.Addr, hostname string) error {
	return updatePTR(ctx, runtime, address, hostname)
}

func (RFC2136) DeletePTR(ctx context.Context, runtime domain.ReverseDNSRuntime,
	address netip.Addr) error {
	return updatePTR(ctx, runtime, address, "")
}

func updatePTR(ctx context.Context, runtime domain.ReverseDNSRuntime,
	address netip.Addr, hostname string) error {
	provider := runtime.Provider
	if provider.Lifecycle != "active" || provider.Server == "" || provider.Zone == "" ||
		provider.KeyName == "" || len(runtime.Secret) == 0 || !address.IsValid() ||
		provider.TimeoutSeconds < 1 || provider.TimeoutSeconds > 30 ||
		provider.TTL < 60 || provider.TTL > 86400 {
		return fmt.Errorf("reverse DNS update contract is invalid")
	}
	owner, err := dns.ReverseAddr(address.Unmap().String())
	if err != nil || !dns.IsSubDomain(provider.Zone, owner) {
		return fmt.Errorf("reverse DNS address is outside the configured zone")
	}
	message := new(dns.Msg)
	message.SetUpdate(provider.Zone)
	message.RemoveRRset([]dns.RR{&dns.PTR{Hdr: dns.RR_Header{Name: owner,
		Rrtype: dns.TypePTR, Class: dns.ClassANY}}})
	if hostname != "" {
		hostname = dns.Fqdn(strings.ToLower(strings.TrimSpace(hostname)))
		if _, ok := dns.IsDomainName(hostname); !ok {
			return fmt.Errorf("reverse DNS hostname is invalid")
		}
		message.Insert([]dns.RR{&dns.PTR{Hdr: dns.RR_Header{Name: owner,
			Rrtype: dns.TypePTR, Class: dns.ClassINET, Ttl: provider.TTL}, Ptr: hostname}})
	}
	message.SetTsig(provider.KeyName, provider.Algorithm, 300, time.Now().Unix())
	client := &dns.Client{Net: "tcp", Timeout: time.Duration(provider.TimeoutSeconds) * time.Second,
		TsigSecret: map[string]string{provider.KeyName: string(runtime.Secret)}}
	connection, err := client.DialContext(ctx, provider.Server)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("RFC 2136 connection failed")
	}
	defer connection.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopCancel()
	response, _, err := client.ExchangeWithConnContext(ctx, message, connection)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("RFC 2136 exchange failed")
	}
	if response == nil {
		return fmt.Errorf("RFC 2136 server returned no response")
	}
	// The DNS client verifies a signature when present, but also accepts
	// unsigned messages. A signed update requires an authenticated response.
	signature := response.IsTsig()
	if signature == nil || !strings.EqualFold(signature.Hdr.Name, provider.KeyName) ||
		!strings.EqualFold(signature.Algorithm, provider.Algorithm) || signature.Error != 0 {
		return fmt.Errorf("RFC 2136 response authentication failed")
	}
	if response.Rcode != dns.RcodeSuccess {
		return fmt.Errorf("RFC 2136 server rejected update: %s", dns.RcodeToString[response.Rcode])
	}
	return nil
}
