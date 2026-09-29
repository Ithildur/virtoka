package guestinit

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"

	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

// Network replaces only network data. Windows Config Drive has no independent
// network replay contract; changing its UUID could also replay password setup.
func Network(image *iso9660.Image, nics []nodeproto.NativeProvisionNIC, replaceAll bool, removeIndex uint8) ([]byte, error) {
	metadata, err := ReadFile(image, "meta-data")
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	var identity map[string]any
	if json.Unmarshal(metadata, &identity) != nil || identity["virtoka-init-policy"] != float64(1) {
		return nil, ErrUnsupported
	}
	user, err := ReadFile(image, "user-data")
	if err != nil {
		return nil, err
	}
	defer clear(user)
	network, err := noCloudNetwork(nics)
	if err != nil {
		return nil, err
	}
	if !replaceAll {
		previous, err := ReadFile(image, "network-config")
		if err != nil {
			return nil, err
		}
		var current, replacement struct {
			Version   int                       `json:"version"`
			Ethernets map[string]jsontext.Value `json:"ethernets"`
		}
		if json.Unmarshal(previous, &current) != nil || json.Unmarshal(network, &replacement) != nil ||
			current.Version != 2 || current.Ethernets == nil {
			return nil, fmt.Errorf("invalid initialization network")
		}
		delete(current.Ethernets, fmt.Sprintf("eth%d", removeIndex))
		for key, value := range replacement.Ethernets {
			current.Ethernets[key] = value
		}
		network, err = json.Marshal(current)
		if err != nil {
			return nil, err
		}
	}
	return EncodeISO("cidata", []File{{Name: "meta-data", Content: metadata},
		{Name: "user-data", Content: user}, {Name: "network-config", Content: network}})
}
