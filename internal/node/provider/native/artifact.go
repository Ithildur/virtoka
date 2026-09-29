package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const (
	maximumDomainArtifactBytes   = 4 << 20
	maximumNWFilterArtifactBytes = 512 << 10
	maximumProviderArtifactBytes = 8 << 20
	maximumProviderFilters       = 128
)

// ProviderArtifacts returns the upstream libvirt domain document and its
// complete nwfilter graph only after two identical reads prove a stable set.
// The caller either stores protected documents or seals the complete set in
// one recovery package before persistence.
func (driver *Driver) ProviderArtifacts(ctx context.Context,
	request nodeproto.NativeProviderArtifactRequest) (nodeproto.NativeProviderArtifactSet, error) {
	if request.Validate() != nil {
		return nodeproto.NativeProviderArtifactSet{}, provider.ErrInvalidTarget
	}
	var artifacts nodeproto.NativeProviderArtifactSet
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil || digest != request.ExpectedConfigurationDigest {
			return provider.ErrConfigChanged
		}
		first, err := providerArtifactsForRequest(ctx, session, ref, config, request.RecoveryArchive)
		if err != nil {
			return err
		}
		fresh, err := readDomain(session, ref, false)
		if err != nil {
			clearProviderArtifacts(first)
			return err
		}
		freshDigest, err := configurationDigest(fresh)
		if err != nil || freshDigest != request.ExpectedConfigurationDigest {
			clearProviderArtifacts(first)
			return provider.ErrConfigChanged
		}
		second, err := providerArtifactsForRequest(ctx, session, ref, fresh, request.RecoveryArchive)
		if err != nil {
			clearProviderArtifacts(first)
			return err
		}
		if first.Digest != second.Digest {
			clearProviderArtifacts(first)
			clearProviderArtifacts(second)
			return provider.ErrConfigChanged
		}
		clearProviderArtifacts(first)
		artifacts = second
		return nil
	})
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	if artifacts.Validate() != nil {
		clearProviderArtifacts(artifacts)
		return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("Native Provider artifact set is invalid")
	}
	return artifacts, nil
}

func providerArtifactsForRequest(ctx context.Context, session Session, ref DomainRef, config domainConfig,
	recoveryArchive bool) (nodeproto.NativeProviderArtifactSet, error) {
	if !recoveryArchive {
		return providerArtifacts(session, ref.UUID, config.raw, false)
	}
	// Recovery is the last preflight before Panel stops metering for takeover.
	power, err := session.DomainState(ref)
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	if power != domain.PowerStateStopped {
		return nodeproto.NativeProviderArtifactSet{}, provider.ErrProviderBusy
	}
	secure, ok := session.(SecureDomainSession)
	if !ok {
		return nodeproto.NativeProviderArtifactSet{},
			fmt.Errorf("%w: secure libvirt domain reads", provider.ErrCapabilityMissing)
	}
	document, err := secure.DomainSecureXML(ref)
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	parsed, err := parseDomain(document)
	if err != nil || parsed.UUID != ref.UUID || parsed.MarkerState != config.MarkerState ||
		(parsed.Marker == nil) != (config.Marker == nil) {
		return nodeproto.NativeProviderArtifactSet{}, provider.ErrConfigChanged
	}
	if parsed.Marker != nil && *parsed.Marker != *config.Marker {
		return nodeproto.NativeProviderArtifactSet{}, provider.ErrConfigChanged
	}
	set, err := providerArtifacts(session, ref.UUID, document, true)
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	policies, err := managedVirtFusionPolicies(ctx, config)
	if err != nil {
		clearProviderArtifacts(set)
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	if len(policies) == 0 {
		return set, nil
	}
	slices.SortFunc(policies, func(a, b nodeproto.NativeProviderArtifact) int { return strings.Compare(a.Name, b.Name) })
	set.Artifacts = append(set.Artifacts, policies...)
	set.Digest, err = nodeproto.NativeProviderArtifactSetDigest(set.Artifacts)
	if err != nil || set.Validate() != nil {
		clearProviderArtifacts(set)
		return nodeproto.NativeProviderArtifactSet{}, provider.ErrConfigChanged
	}
	return set, nil
}

func protectedProviderArtifacts(session Session, domainName, document string) (nodeproto.NativeProviderArtifactSet, error) {
	return providerArtifacts(session, domainName, document, false)
}

func providerArtifacts(session Session, domainName, document string,
	recoveryArchive bool) (nodeproto.NativeProviderArtifactSet, error) {
	dependencies, err := providerArtifactDependencies(document, "domain", "")
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	domainArtifact, err := providerDomainArtifact(domainName, document, recoveryArchive)
	if err != nil {
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	domainArtifact.Dependencies = dependencies
	artifacts := []nodeproto.NativeProviderArtifact{domainArtifact}
	if len(dependencies) > 0 {
		filters, ok := session.(NWFilterSession)
		if !ok {
			clearProviderArtifacts(nodeproto.NativeProviderArtifactSet{Artifacts: artifacts})
			return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("%w: libvirt nwfilter reads", provider.ErrCapabilityMissing)
		}
		filterArtifacts, err := protectedNWFilterGraph(filters, dependencies)
		if err != nil {
			clearProviderArtifacts(nodeproto.NativeProviderArtifactSet{Artifacts: artifacts})
			return nodeproto.NativeProviderArtifactSet{}, err
		}
		artifacts = append(artifacts, filterArtifacts...)
	}
	slices.SortFunc(artifacts, func(left, right nodeproto.NativeProviderArtifact) int {
		return strings.Compare(left.Kind+"\x00"+left.Name, right.Kind+"\x00"+right.Name)
	})
	total := 0
	for _, artifact := range artifacts {
		total += len(artifact.Data)
	}
	if total > maximumProviderArtifactBytes {
		clearProviderArtifacts(nodeproto.NativeProviderArtifactSet{Artifacts: artifacts})
		return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("libvirt Provider artifact set is oversized")
	}
	digest, err := nodeproto.NativeProviderArtifactSetDigest(artifacts)
	if err != nil {
		clearProviderArtifacts(nodeproto.NativeProviderArtifactSet{Artifacts: artifacts})
		return nodeproto.NativeProviderArtifactSet{}, err
	}
	set := nodeproto.NativeProviderArtifactSet{FormatVersion: 1, Digest: digest, Artifacts: artifacts}
	if set.Validate() != nil {
		clearProviderArtifacts(set)
		return nodeproto.NativeProviderArtifactSet{}, fmt.Errorf("libvirt Provider artifact set is invalid")
	}
	return set, nil
}

func protectedDomainArtifact(name, document string) (nodeproto.NativeProviderArtifact, error) {
	return providerDomainArtifact(name, document, false)
}

func providerDomainArtifact(name, document string, recoveryArchive bool) (nodeproto.NativeProviderArtifact, error) {
	if document == "" || len(document) > maximumDomainArtifactBytes {
		return nodeproto.NativeProviderArtifact{}, fmt.Errorf("libvirt domain artifact is empty or oversized")
	}
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	tokens := make([]xml.Token, 0, 256)
	changed := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nodeproto.NativeProviderArtifact{}, fmt.Errorf("parse libvirt domain artifact: %w", err)
		}
		if !recoveryArchive {
			if start, ok := token.(xml.StartElement); ok && start.Name.Local == "graphics" {
				attributes := start.Attr[:0]
				for _, attribute := range start.Attr {
					if attribute.Name.Local == "passwd" || attribute.Name.Local == "passwdValidTo" {
						changed = true
						continue
					}
					attributes = append(attributes, attribute)
				}
				start.Attr = attributes
				token = start
			}
		}
		tokens = append(tokens, xml.CopyToken(token))
	}
	raw := []byte(document)
	if changed {
		var output bytes.Buffer
		encoder := xml.NewEncoder(&output)
		for _, token := range tokens {
			if err := encodeDomainToken(encoder, token); err != nil {
				return nodeproto.NativeProviderArtifact{}, fmt.Errorf("encode libvirt domain artifact: %w", err)
			}
		}
		if err := encoder.Flush(); err != nil {
			return nodeproto.NativeProviderArtifact{}, fmt.Errorf("flush libvirt domain artifact: %w", err)
		}
		if output.Len() == 0 || output.Len() > maximumDomainArtifactBytes {
			return nodeproto.NativeProviderArtifact{}, fmt.Errorf("sanitized libvirt domain artifact is oversized")
		}
		raw = output.Bytes()
	}
	digest := sha256.Sum256(raw)
	return nodeproto.NativeProviderArtifact{
		Kind: "domain", Name: name, MediaType: "application/vnd.libvirt.domain+xml", FormatVersion: 1,
		Digest: "sha256:" + hex.EncodeToString(digest[:]), Data: raw,
	}, nil
}

func protectedNWFilterGraph(session NWFilterSession, roots []string) ([]nodeproto.NativeProviderArtifact, error) {
	queue := slices.Clone(roots)
	slices.Sort(queue)
	seen := make(map[string]struct{}, len(queue))
	result := make([]nodeproto.NativeProviderArtifact, 0, len(queue))
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, exists := seen[name]; exists {
			continue
		}
		if len(seen) >= maximumProviderFilters {
			return nil, fmt.Errorf("libvirt nwfilter graph is too large")
		}
		seen[name] = struct{}{}
		document, found, err := session.LookupNWFilter(name)
		if err != nil {
			return nil, fmt.Errorf("read libvirt nwfilter %q: %w", name, err)
		}
		if !found {
			return nil, fmt.Errorf("libvirt nwfilter %q is absent", name)
		}
		if document == "" || len(document) > maximumNWFilterArtifactBytes {
			return nil, fmt.Errorf("libvirt nwfilter %q is empty or oversized", name)
		}
		dependencies, err := providerArtifactDependencies(document, "filter", name)
		if err != nil {
			return nil, fmt.Errorf("parse libvirt nwfilter %q: %w", name, err)
		}
		digest := sha256.Sum256([]byte(document))
		result = append(result, nodeproto.NativeProviderArtifact{Kind: "nwfilter", Name: name,
			MediaType: "application/vnd.libvirt.nwfilter+xml", FormatVersion: 1,
			Digest: "sha256:" + hex.EncodeToString(digest[:]), Dependencies: dependencies,
			Data: []byte(document)})
		queue = append(queue, dependencies...)
		slices.Sort(queue)
	}
	return result, nil
}

func providerArtifactDependencies(document, root, expectedName string) ([]string, error) {
	decoder := xml.NewDecoder(strings.NewReader(document))
	decoder.Strict = true
	dependencies := make(map[string]struct{})
	foundRoot := false
	stack := make([]string, 0, 8)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if _, ok := token.(xml.EndElement); ok {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if !foundRoot {
			if start.Name.Local != root {
				return nil, fmt.Errorf("root element must be %s", root)
			}
			foundRoot = true
			if expectedName != "" && xmlAttribute(start.Attr, "name") != expectedName {
				return nil, fmt.Errorf("nwfilter name does not match lookup")
			}
		}
		isDependency := start.Name.Local == "filterref" &&
			(root == "domain" && len(stack) > 0 && stack[len(stack)-1] == "interface" ||
				root == "filter" && len(stack) == 1 && stack[0] == "filter")
		stack = append(stack, start.Name.Local)
		if !isDependency {
			continue
		}
		name := xmlAttribute(start.Attr, "filter")
		if !validProviderArtifactName(name) {
			return nil, fmt.Errorf("nwfilter dependency name is invalid")
		}
		dependencies[name] = struct{}{}
	}
	if !foundRoot {
		return nil, fmt.Errorf("XML document has no root element")
	}
	result := make([]string, 0, len(dependencies))
	for dependency := range dependencies {
		result = append(result, dependency)
	}
	slices.Sort(result)
	return result, nil
}

func xmlAttribute(attributes []xml.Attr, name string) string {
	for _, attribute := range attributes {
		if attribute.Name.Local == name {
			return attribute.Value
		}
	}
	return ""
}

func validProviderArtifactName(value string) bool {
	if value == "" || len(value) > 256 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func clearProviderArtifacts(set nodeproto.NativeProviderArtifactSet) {
	for index := range set.Artifacts {
		clear(set.Artifacts[index].Data)
	}
}
