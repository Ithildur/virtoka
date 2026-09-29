package networkconfig

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/vishvananda/netlink"
)

// Manager owns the fixed configuration directory and one recoverable reload.
type Manager struct {
	mu                    sync.Mutex
	configRoot, stateRoot string
	links                 func() ([]netlink.Link, error)
	run                   func(context.Context, string, ...string) error
	probe                 func(context.Context) error
	reloadAvailable       func() bool
}

type transaction struct {
	OperationID domain.OperationID `json:"operation_id"`
	InputDigest string             `json:"input_digest"`
	Before      []file             `json:"before"`
	After       []file             `json:"after"`
	Working     []file             `json:"working"`
	Confirmed   bool               `json:"confirmed"`
}

// New fixes all file paths and commands locally. No caller can supply shell
// text, a filesystem target, a reload executable or configuration directives.
func New(stateRoot string, probe func(context.Context) error) *Manager {
	return &Manager{configRoot: "/etc/network", stateRoot: filepath.Join(stateRoot, "network-configuration"), links: netlink.LinkList, probe: probe,
		reloadAvailable: func() bool { _, err := exec.LookPath("ifreload"); return err == nil },
		run: func(ctx context.Context, name string, args ...string) error {
			command := exec.CommandContext(ctx, name, args...)
			output, err := command.CombinedOutput()
			if err != nil {
				if len(output) > 4096 {
					output = output[:4096]
				}
				return fmt.Errorf("%s: %w: %s", name, err, output)
			}
			return nil
		},
	}
}

func writeAtomic(path string, raw []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".network-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (manager *Manager) journal(value transaction) error {
	if err := os.MkdirAll(manager.stateRoot, 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(manager.stateRoot, "pending.json"), raw, 0600)
}

func (manager *Manager) install(files []file) error {
	for _, file := range files {
		rel, err := filepath.Rel(manager.configRoot, file.Path)
		if err != nil || rel == ".." || filepath.IsAbs(rel) || len(rel) > 3 && rel[:3] == "../" {
			return fmt.Errorf("invalid rollback configuration path")
		}
		if err := writeAtomic(file.Path, []byte(file.Text), os.FileMode(file.Mode)); err != nil {
			return err
		}
	}
	return nil
}

func (manager *Manager) prepareReload(files []file, value *transaction) error {
	links, err := manager.links()
	if err != nil {
		return err
	}
	value.Working = reloadFiles(files, links)
	return manager.journal(*value)
}

func (manager *Manager) reload(ctx context.Context, files, protected []file) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := manager.install(protected); err != nil {
		return err
	}
	reloadErr := manager.run(ctx, "ifreload", "--all")
	current, err := manager.readFiles()
	if err != nil || revision(current) != revision(protected) {
		return errors.Join(provider.ErrWriteUncertain, provider.ErrConfigChanged, reloadErr, err)
	}
	// Dynamic guest ports belong to the hypervisor. Their names are supplied
	// only to this reload; they must not become persistent interface settings.
	return errors.Join(reloadErr, manager.install(files))
}

func (manager *Manager) restore(ctx context.Context, value transaction) error {
	current, err := manager.readFiles()
	if err != nil {
		return err
	}
	if !knownFiles(current, value) {
		return provider.ErrConfigChanged
	}
	if err := manager.install(value.Before); err != nil {
		return err
	}
	if err := manager.prepareReload(value.Before, &value); err != nil {
		return err
	}
	return manager.reload(ctx, value.Before, value.Working)
}

// A crash may interrupt a multi-file install. Only restore files whose current
// contents belong to this transaction; external edits remain untouched.
func knownFiles(current []file, value transaction) bool {
	if len(current) != len(value.Before) {
		return false
	}
	for _, actual := range current {
		known := false
		for _, files := range [][]file{value.Before, value.After, value.Working} {
			if slices.Contains(files, actual) {
				known = true
				break
			}
		}
		if !known {
			return false
		}
	}
	return true
}

// Recover restores an interrupted reload before the Node starts normal work.
// A confirmed transaction is kept until its durable Operation has completed.
func (manager *Manager) Recover(ctx context.Context) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(manager.stateRoot, "pending.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var value transaction
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if value.Confirmed {
		return nil
	}
	if err := manager.restore(ctx, value); err != nil {
		return err
	}
	return os.Remove(filepath.Join(manager.stateRoot, "pending.json"))
}

// Apply validates and journals the entire file set before one reload. Failed
// reloads or fresh control connections restore the previous files and network.
func (manager *Manager) Apply(ctx context.Context, id domain.OperationID, digest string, change domain.NetworkConfigurationChange) (domain.NetworkConfiguration, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if change.Validate() != nil {
		return domain.NetworkConfiguration{}, provider.ErrInvalidTarget
	}
	if !manager.reloadAvailable() || manager.probe == nil {
		return domain.NetworkConfiguration{}, provider.ErrCapabilityMissing
	}
	if _, err := os.Stat(filepath.Join(manager.stateRoot, "pending.json")); err == nil {
		return domain.NetworkConfiguration{}, provider.ErrProviderBusy
	} else if !errors.Is(err, os.ErrNotExist) {
		return domain.NetworkConfiguration{}, err
	}
	if _, err := os.Stat(filepath.Join(manager.configRoot, "interfaces.new")); err == nil {
		return domain.NetworkConfiguration{}, fmt.Errorf("%w: PVE has pending network changes", provider.ErrConfigChanged)
	} else if !errors.Is(err, os.ErrNotExist) {
		return domain.NetworkConfiguration{}, err
	}
	before, err := manager.readFiles()
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	baseRevision := revision(before)
	if baseRevision != change.BaseRevision {
		return domain.NetworkConfiguration{}, provider.ErrConfigChanged
	}
	configured, err := parse(before)
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	observed, err := manager.observe(baseRevision, maps.Clone(configured))
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	links, err := manager.links()
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	guestMasters := make(map[int]bool)
	for _, link := range links {
		if guestPort(link) && link.Attrs().MasterIndex != 0 {
			guestMasters[link.Attrs().MasterIndex] = true
		}
	}
	for _, edit := range change.Changes {
		var current *domain.InterfaceConfiguration
		for _, spec := range observed.Interfaces {
			if spec.Name == edit.Name {
				current = new(spec)
				break
			}
		}
		if edit.Name == "lo" || current == nil && (edit.Spec == nil || edit.Spec.Kind == "eth") || current != nil &&
			(edit.Spec == nil && current.Kind == "eth" || edit.Spec != nil && current.Kind != edit.Spec.Kind) {
			return domain.NetworkConfiguration{}, provider.ErrInvalidTarget
		}
		if edit.Spec != nil && edit.Spec.Kind == "bridge" && (current == nil && edit.Spec.MTU != 0 || current != nil && edit.Spec.MTU != current.MTU) {
			return domain.NetworkConfiguration{}, fmt.Errorf("%w: bridge MTU is inherited from its member interfaces", provider.ErrInvalidTarget)
		}
		disabling := edit.Spec == nil || current != nil && current.Kind == "bridge" && current.Autostart && !edit.Spec.Autostart
		for _, link := range links {
			if link.Attrs().Name == edit.Name {
				if current == nil {
					return domain.NetworkConfiguration{}, provider.ErrInvalidTarget
				}
				if disabling && guestMasters[link.Attrs().Index] {
					return domain.NetworkConfiguration{}, provider.ErrProviderBusy
				}
			}
			if !guestPort(link) {
				continue
			}
			if link.Attrs().Name == edit.Name {
				return domain.NetworkConfiguration{}, provider.ErrInvalidTarget
			}
			if edit.Spec != nil && slices.Contains(edit.Spec.Members, link.Attrs().Name) {
				return domain.NetworkConfiguration{}, provider.ErrInvalidTarget
			}
		}
	}
	after, err := render(before, manager.configRoot, change, configured)
	if err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrInvalidTarget, err)
	}
	parsed, err := parse(after)
	if err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrInvalidTarget, err)
	}
	for _, edit := range change.Changes {
		spec, exists := parsed[edit.Name]
		if edit.Spec == nil && exists || edit.Spec != nil && (!exists || !domain.InterfaceConfigurationEqual(spec, *edit.Spec)) {
			return domain.NetworkConfiguration{}, fmt.Errorf("%w: rendered configuration differs for %s", provider.ErrInvalidTarget, edit.Name)
		}
	}
	if _, err := manager.observe(revision(after), parsed); err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrInvalidTarget, err)
	}
	if err := os.MkdirAll(manager.stateRoot, 0700); err != nil {
		return domain.NetworkConfiguration{}, err
	}
	candidate := filepath.Join(manager.stateRoot, "candidate.interfaces")
	if err := writeAtomic(candidate, []byte(flattened(after)), 0600); err != nil {
		return domain.NetworkConfiguration{}, err
	}
	defer os.Remove(candidate)
	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	err = manager.run(checkCtx, "ifquery", "--list", "--interfaces", candidate)
	cancel()
	if err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrInvalidTarget, err)
	}
	probeCtx, probeCancel := context.WithTimeout(ctx, 15*time.Second)
	err = manager.probe(probeCtx)
	probeCancel()
	if err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrProviderUnavailable, err)
	}
	current, err := manager.readFiles()
	if err != nil {
		return domain.NetworkConfiguration{}, err
	}
	if revision(current) != change.BaseRevision {
		return domain.NetworkConfiguration{}, provider.ErrConfigChanged
	}
	value := transaction{OperationID: id, InputDigest: digest, Before: before, After: after}
	if err := manager.prepareReload(after, &value); err != nil {
		return domain.NetworkConfiguration{}, err
	}
	applyErr := manager.reload(ctx, after, value.Working)
	if applyErr == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		applyErr = manager.probe(probeCtx)
		cancel()
	}
	var result domain.NetworkConfiguration
	if applyErr == nil {
		actual, readErr := manager.readFiles()
		if readErr != nil || revision(actual) != revision(after) {
			return domain.NetworkConfiguration{}, errors.Join(provider.ErrWriteUncertain, provider.ErrConfigChanged, readErr)
		}
		result, applyErr = manager.snapshot(actual)
		if applyErr == nil && !change.Matches(result) {
			applyErr = provider.ErrConfigChanged
		}
	}
	if errors.Is(applyErr, provider.ErrWriteUncertain) {
		return domain.NetworkConfiguration{}, applyErr
	}
	if applyErr != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		rollbackErr := manager.restore(rollbackCtx, value)
		cancel()
		if rollbackErr != nil {
			return domain.NetworkConfiguration{}, errors.Join(provider.ErrWriteUncertain, applyErr, rollbackErr)
		}
		if err := os.Remove(filepath.Join(manager.stateRoot, "pending.json")); err != nil {
			return domain.NetworkConfiguration{}, errors.Join(provider.ErrWriteUncertain, err)
		}
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrNetworkChangeRolledBack, applyErr)
	}
	value.Confirmed = true
	if err := manager.journal(value); err != nil {
		return domain.NetworkConfiguration{}, errors.Join(provider.ErrWriteUncertain, err)
	}
	return result, nil
}

// Result recovers only the exact transaction that passed connectivity checking.
func (manager *Manager) Result(id domain.OperationID, digest string) (domain.NetworkConfiguration, bool, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(manager.stateRoot, "pending.json"))
	if errors.Is(err, os.ErrNotExist) {
		return domain.NetworkConfiguration{}, false, nil
	}
	if err != nil {
		return domain.NetworkConfiguration{}, false, err
	}
	var value transaction
	if err := json.Unmarshal(raw, &value); err != nil {
		return domain.NetworkConfiguration{}, false, err
	}
	if value.OperationID != id || value.InputDigest != digest {
		return domain.NetworkConfiguration{}, false, nil
	}
	if !value.Confirmed {
		return domain.NetworkConfiguration{}, false, provider.ErrWriteUncertain
	}
	files, err := manager.readFiles()
	if err != nil {
		return domain.NetworkConfiguration{}, false, err
	}
	if revision(files) != revision(value.After) {
		return domain.NetworkConfiguration{}, false, provider.ErrConfigChanged
	}
	result, err := manager.snapshot(files)
	return result, err == nil, err
}

// Complete removes the rollback file only after the Node Operation is durable.
func (manager *Manager) Complete(id domain.OperationID, digest string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	path := filepath.Join(manager.stateRoot, "pending.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var value transaction
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if value.OperationID != id || value.InputDigest != digest || !value.Confirmed {
		return provider.ErrConfigChanged
	}
	return os.Remove(path)
}

// Pending identifies the retained transaction for startup operation recovery.
func (manager *Manager) Pending() (domain.OperationID, error) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	raw, err := os.ReadFile(filepath.Join(manager.stateRoot, "pending.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var value transaction
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value.OperationID, nil
}
