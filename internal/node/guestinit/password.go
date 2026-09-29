package guestinit

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/kdomanski/iso9660"
)

// ErrUnsupported means an image is outside the managed initialization contract.
var ErrUnsupported = errors.New("unsupported initialization image")

// Password changes the password intent while preserving first-install and network data.
func Password(image *iso9660.Image, instanceID, username string, password []byte) ([]byte, error) {
	metadata, err := ReadFile(image, "meta-data")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		defer clear(metadata)
		var document map[string]any
		if json.Unmarshal(metadata, &document) != nil || document["instance-id"] == nil {
			return nil, fmt.Errorf("invalid NoCloud initialization identity")
		}
		if document["virtoka-init-policy"] != float64(1) {
			return nil, ErrUnsupported
		}
		document["instance-id"] = instanceID
		metadata, err = json.Marshal(document)
		if err != nil {
			return nil, fmt.Errorf("encode password initialization identity")
		}
		network, err := ReadFile(image, "network-config")
		if err != nil {
			return nil, fmt.Errorf("read password initialization network")
		}
		hashed, err := HashPassword(password)
		if err != nil {
			return nil, err
		}
		original, err := ReadFile(image, "user-data")
		if err != nil {
			return nil, fmt.Errorf("read password initialization user")
		}
		defer clear(original)
		var saved map[string]any
		if json.Unmarshal(bytes.TrimPrefix(original, []byte("#cloud-config\n")), &saved) != nil {
			return nil, fmt.Errorf("invalid NoCloud initialization user")
		}
		timezone, _ := saved["timezone"].(string)
		configuration := noCloudConfig(timezone)
		for _, key := range []string{"user", "hostname", "manage_etc_hosts", "disable_root", "preserve_hostname", "ssh_deletekeys"} {
			if value, exists := saved[key]; exists {
				configuration[key] = value
			}
		}
		configuration["ssh_pwauth"] = true
		configuration["chpasswd"] = map[string]any{"expire": false, "users": []map[string]string{
			{"name": username, "password": hashed, "type": "hash"},
		}}
		user, err := json.Marshal(configuration)
		if err != nil {
			return nil, fmt.Errorf("encode password initialization user")
		}
		user = append([]byte("#cloud-config\n"), user...)
		defer clear(user)
		return EncodeISO("cidata", []File{{Name: "meta-data", Content: metadata},
			{Name: "network-config", Content: network}, {Name: "user-data", Content: user}})
	}
	if !strings.EqualFold(username, "Administrator") {
		return nil, ErrUnsupported
	}
	metadata, err = ReadFile(image, "openstack/latest/meta_data.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	defer clear(metadata)
	var document map[string]any
	if json.Unmarshal(metadata, &document) != nil || document["uuid"] == nil {
		return nil, fmt.Errorf("invalid Config Drive initialization identity")
	}
	document["uuid"] = instanceID
	document["admin_pass"] = string(password)
	metadata, err = json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode Config Drive password")
	}
	defer clear(metadata)
	network, err := ReadFile(image, "openstack/latest/network_data.json")
	if err != nil {
		return nil, fmt.Errorf("read Config Drive network")
	}
	files := []File{{Name: "openstack/latest/meta_data.json", Content: metadata},
		{Name: "openstack/latest/network_data.json", Content: network}}
	userData, err := ReadFile(image, configDriveUserData)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read Config Drive user data: %w", err)
	}
	defer clear(userData)
	// The new instance ID may replay user data. Carry only our timezone setting.
	if encoded, ok := strings.CutPrefix(string(userData), windowsTimezonePrefix); ok {
		if zone, err := strconv.Unquote(strings.TrimSuffix(encoded, "\n")); err == nil && domain.ValidGuestTimezone(zone) {
			files = append(files, windowsTimezoneData(zone))
		}
	}
	return EncodeISO("config-2", files)
}

// ReadFile reads a bounded file from an initialization image.
func ReadFile(image *iso9660.Image, path string) ([]byte, error) {
	current, err := image.RootDir()
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(path, "/") {
		// GetChildren assumes at least the two ISO directory entries. The
		// reader can return an empty set after a failed directory read.
		children, err := current.GetAllChildren()
		if err != nil {
			return nil, err
		}
		if len(children) < 2 {
			return nil, fmt.Errorf("initialization directory is incomplete or unreadable")
		}
		var found *iso9660.File
		for _, child := range children {
			if child.Name() == name {
				found = child
				break
			}
		}
		if found == nil {
			return nil, os.ErrNotExist
		}
		current = found
	}
	if current.IsDir() {
		return nil, fmt.Errorf("initialization file is a directory")
	}
	raw, err := io.ReadAll(io.LimitReader(current.Reader(), MaximumSeedSize+1))
	if err != nil {
		clear(raw)
		return nil, fmt.Errorf("read initialization file: %w", err)
	}
	if len(raw) > MaximumSeedSize {
		clear(raw)
		return nil, fmt.Errorf("initialization file exceeds its limit")
	}
	return raw, nil
}
