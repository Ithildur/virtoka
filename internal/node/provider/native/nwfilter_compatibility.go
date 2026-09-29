package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// nwFilterCompatibility is the only write path for preserved libvirt
// nwfilters. It can reproduce an exact protected graph for an adopted domain;
// canonical Native domains never enter this adapter.
type nwFilterCompatibility struct {
	session NWFilterMutationSession
	graph   nwFilterArtifactGraph
}

type nwFilterArtifactGraph struct {
	byName map[string]nodeproto.NativeProviderArtifact
	order  []string
}

func newNWFilterCompatibility(session Session,
	set nodeproto.NativeProviderArtifactSet) (*nwFilterCompatibility, error) {
	graph, err := parseNWFilterArtifactGraph(set)
	if err != nil {
		return nil, err
	}
	if len(graph.order) == 0 {
		return nil, nil
	}
	mutable, ok := session.(NWFilterMutationSession)
	if !ok {
		return nil, provider.ErrCapabilityMissing
	}
	return &nwFilterCompatibility{session: mutable, graph: graph}, nil
}

func parseNWFilterArtifactGraph(set nodeproto.NativeProviderArtifactSet) (nwFilterArtifactGraph, error) {
	if set.Validate() != nil {
		return nwFilterArtifactGraph{}, provider.ErrInvalidTarget
	}
	graph := nwFilterArtifactGraph{byName: make(map[string]nodeproto.NativeProviderArtifact)}
	var roots []string
	for _, artifact := range set.Artifacts {
		if artifact.Kind == nodeproto.NativeArtifactVirtFusionPolicy {
			continue
		}
		root, expectedName := "filter", artifact.Name
		if artifact.Kind == "domain" {
			root, expectedName = "domain", ""
		}
		dependencies, err := providerArtifactDependencies(string(artifact.Data), root, expectedName)
		if err != nil || !slices.Equal(dependencies, artifact.Dependencies) {
			return nwFilterArtifactGraph{}, fmt.Errorf("protected libvirt dependency graph differs from XML")
		}
		if artifact.Kind == "domain" {
			roots = slices.Clone(artifact.Dependencies)
			continue
		}
		graph.byName[artifact.Name] = artifact
	}

	visiting := make(map[string]bool, len(graph.byName))
	complete := make(map[string]bool, len(graph.byName))
	var visit func(string) error
	visit = func(name string) error {
		if complete[name] {
			return nil
		}
		if visiting[name] {
			return fmt.Errorf("protected libvirt nwfilter dependency cycle")
		}
		artifact, exists := graph.byName[name]
		if !exists {
			return fmt.Errorf("protected libvirt nwfilter dependency is absent")
		}
		visiting[name] = true
		for _, dependency := range artifact.Dependencies {
			if err := visit(dependency); err != nil {
				return err
			}
		}
		delete(visiting, name)
		complete[name] = true
		graph.order = append(graph.order, name)
		return nil
	}
	for _, root := range roots {
		if err := visit(root); err != nil {
			return nwFilterArtifactGraph{}, err
		}
	}
	if len(complete) != len(graph.byName) {
		return nwFilterArtifactGraph{}, fmt.Errorf("protected libvirt nwfilter graph contains an unreferenced document")
	}
	return graph, nil
}

// preflight proves that every existing shared name is byte-identical. An
// absent name is allowed because restore will create it; a read failure is not
// treated as absence.
func (compatibility *nwFilterCompatibility) preflight() error {
	if compatibility == nil {
		return nil
	}
	for _, name := range compatibility.graph.order {
		document, found, err := compatibility.session.LookupNWFilter(name)
		if err != nil {
			return fmt.Errorf("read destination libvirt nwfilter %q: %w", name, err)
		}
		if found && nwFilterDigest(document) != compatibility.graph.byName[name].Digest {
			return fmt.Errorf("%w: destination libvirt nwfilter %q conflicts with protected graph", provider.ErrOwnershipConflict, name)
		}
	}
	return nil
}

// restore defines only missing documents, dependency first. Existing shared
// filters are never redefined. The returned names are exactly those created by
// this call and are the only names rollback may remove.
func (compatibility *nwFilterCompatibility) restore() ([]string, error) {
	if compatibility == nil {
		return nil, nil
	}
	if err := compatibility.preflight(); err != nil {
		return nil, err
	}
	created := make([]string, 0, len(compatibility.graph.order))
	for _, name := range compatibility.graph.order {
		document, found, err := compatibility.session.LookupNWFilter(name)
		if err != nil {
			return nil, errors.Join(err, compatibility.rollback(created))
		}
		if found {
			if nwFilterDigest(document) != compatibility.graph.byName[name].Digest {
				conflict := fmt.Errorf("destination libvirt nwfilter %q changed after preflight", name)
				return nil, errors.Join(conflict, compatibility.rollback(created))
			}
			continue
		}
		artifact := compatibility.graph.byName[name]
		if err := compatibility.session.DefineNWFilter(string(artifact.Data)); err != nil {
			return nil, errors.Join(err, compatibility.rollback(created))
		}
		created = append(created, name)
		document, exists, err := compatibility.session.LookupNWFilter(name)
		if err != nil || !exists || nwFilterDigest(document) != artifact.Digest {
			readbackErr := fmt.Errorf("created libvirt nwfilter %q differs from protected graph", name)
			return nil, errors.Join(readbackErr, err, compatibility.rollback(created))
		}
	}
	return created, nil
}

func (compatibility *nwFilterCompatibility) rollback(created []string) error {
	if compatibility == nil {
		return nil
	}
	var rollbackErr error
	for index := len(created) - 1; index >= 0; index-- {
		name := created[index]
		document, found, err := compatibility.session.LookupNWFilter(name)
		if err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("read created libvirt nwfilter %q: %w", name, err))
			continue
		}
		if !found {
			continue
		}
		if nwFilterDigest(document) != compatibility.graph.byName[name].Digest {
			rollbackErr = errors.Join(rollbackErr,
				fmt.Errorf("created libvirt nwfilter %q changed before rollback", name))
			continue
		}
		if err := compatibility.session.UndefineNWFilter(name); err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("remove created libvirt nwfilter %q: %w", name, err))
		}
	}
	return rollbackErr
}

func nwFilterDigest(document string) string {
	digest := sha256.Sum256([]byte(document))
	return "sha256:" + hex.EncodeToString(digest[:])
}
