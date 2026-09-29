package guestinit

import (
	"bytes"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"net"
	"net/netip"
	"slices"

	"github.com/GehirnInc/crypt/sha512_crypt"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/kdomanski/iso9660"
)

// MaximumSeedSize bounds generated and read initialization images.
const MaximumSeedSize = 16 << 20

type cloudInitEthernet struct {
	Match     cloudInitMatch   `json:"match"`
	SetName   string           `json:"set-name"`
	Addresses []string         `json:"addresses,omitempty"`
	Routes    []cloudInitRoute `json:"routes,omitempty"`
}

type cloudInitMatch struct {
	MAC string `json:"macaddress"`
}

type cloudInitRoute struct {
	To  string `json:"to"`
	Via string `json:"via"`
}

type cloudInitUser struct {
	Name              string   `json:"name"`
	LockPassword      bool     `json:"lock_passwd"`
	Password          string   `json:"hashed_passwd,omitempty"`
	SSHAuthorizedKeys []string `json:"ssh_authorized_keys,omitempty"`
}

// Build encodes one supported OS initialization image from reserved resources.
func Build(operation nodeproto.OperationMeta, target nodeproto.ServerTarget,
	name string, nics []nodeproto.NativeProvisionNIC, initialization domain.GuestInitialization,
	access *domain.GuestSSHAccess, credential *nodeproto.InitialCredential) ([]byte, error) {
	return BuildWithTimezone(operation, target, name, nics, initialization, access, credential, "")
}

// BuildWithTimezone sets the first-boot timezone through the image's initialization protocol.
func BuildWithTimezone(operation nodeproto.OperationMeta, target nodeproto.ServerTarget,
	name string, nics []nodeproto.NativeProvisionNIC, initialization domain.GuestInitialization,
	access *domain.GuestSSHAccess, credential *nodeproto.InitialCredential, timezone string) ([]byte, error) {
	if timezone != "" && !domain.ValidGuestTimezone(timezone) {
		return nil, fmt.Errorf("guest timezone is invalid")
	}
	switch initialization {
	case domain.GuestInitialization{Kind: "linux_cloud_init", DataSource: "nocloud"}:
		return buildNoCloudSeed(operation, target, name, nics, access, credential, timezone)
	case domain.GuestInitialization{Kind: "windows_config_drive", DataSource: "config_drive_v2"}:
		if access != nil {
			return nil, fmt.Errorf("Windows initialization does not support SSH access")
		}
		return buildWindowsConfigDrive(operation, target, name, nics, credential, timezone)
	default:
		return nil, fmt.Errorf("OS initialization protocol is unsupported")
	}
}

func noCloudNetwork(nics []nodeproto.NativeProvisionNIC) ([]byte, error) {
	ethernets := make(map[string]cloudInitEthernet, len(nics))
	for _, nic := range nics {
		name := fmt.Sprintf("eth%d", nic.DeviceIndex)
		device := cloudInitEthernet{Match: cloudInitMatch{MAC: nic.MAC}, SetName: name}
		for _, address := range []struct {
			value *nodeproto.PVEIPConfig
			ipv4  bool
		}{{nic.IPv4, true}, {nic.IPv6, false}} {
			if address.value == nil {
				continue
			}
			prefix := netip.PrefixFrom(netip.MustParseAddr(address.value.Address), int(address.value.PrefixLength))
			device.Addresses = append(device.Addresses, prefix.String())
			if address.value.Gateway != "" {
				to := "::/0"
				if address.ipv4 {
					to = "0.0.0.0/0"
				}
				device.Routes = append(device.Routes, cloudInitRoute{To: to, Via: address.value.Gateway})
			}
		}
		for _, address := range slices.Concat(nic.AdditionalIPv4, nic.RoutedIPv6) {
			prefix := netip.PrefixFrom(netip.MustParseAddr(address.Address), int(address.PrefixLength))
			device.Addresses = append(device.Addresses, prefix.String())
		}
		ethernets[name] = device
	}
	return json.Marshal(struct {
		Version   int                          `json:"version"`
		Ethernets map[string]cloudInitEthernet `json:"ethernets"`
	}{Version: 2, Ethernets: ethernets})
}

func buildNoCloudSeed(operation nodeproto.OperationMeta, target nodeproto.ServerTarget,
	name string, nics []nodeproto.NativeProvisionNIC,
	access *domain.GuestSSHAccess, credential *nodeproto.InitialCredential, timezone string) (seed []byte, err error) {
	metadata, err := json.Marshal(struct {
		InstanceID    string `json:"instance-id"`
		LocalHostname string `json:"local-hostname"`
		Policy        uint32 `json:"virtoka-init-policy"`
	}{
		InstanceID: fmt.Sprintf("%s-%d-%s", target.ServerID,
			operation.BindingGeneration, target.IncarnationID),
		LocalHostname: name,
		Policy:        1,
	})
	if err != nil {
		return nil, err
	}
	var user *cloudInitUser
	if access != nil {
		if err := access.Validate(); err != nil {
			return nil, fmt.Errorf("Native SSH access is invalid")
		}
		user = &cloudInitUser{Name: access.Username, LockPassword: true,
			SSHAuthorizedKeys: slices.Clone(access.PublicKeys)}
	}
	sshPasswordAuth := false
	if credential != nil {
		hashed, err := HashPassword(credential.Password)
		if err != nil {
			return nil, err
		}
		if user == nil {
			user = &cloudInitUser{Name: credential.Username}
		}
		if user.Name != credential.Username {
			return nil, fmt.Errorf("Native SSH and password users differ")
		}
		user.LockPassword = false
		user.Password = hashed
		sshPasswordAuth = true
	}
	configuration := noCloudConfig(timezone)
	// The SSH module runs once per Guest, including if a password was reset
	// before its first boot. Never inherit a template's host private keys.
	configuration["ssh_deletekeys"] = true
	configuration["hostname"], configuration["manage_etc_hosts"] = name, true
	configuration["preserve_hostname"], configuration["disable_root"] = false, false
	configuration["ssh_pwauth"] = sshPasswordAuth
	if user != nil {
		configuration["user"] = user
	}
	userData, err := json.Marshal(configuration)
	if err != nil {
		return nil, err
	}
	userData = append([]byte("#cloud-config\n"), userData...)
	networkData, err := noCloudNetwork(nics)
	if err != nil {
		return nil, err
	}

	return EncodeISO("cidata", []File{
		{Name: "meta-data", Content: metadata},
		{Name: "network-config", Content: networkData},
		{Name: "user-data", Content: userData},
	})
}

// HashPassword returns a salted SHA-512 crypt password for cloud-init.
func HashPassword(password []byte) (string, error) {
	const alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate cloud-init password salt: %w", err)
	}
	defer clear(random)
	salt := make([]byte, len("$6$")+len(random)+1)
	copy(salt, "$6$")
	for index := range random {
		salt[len("$6$")+index] = alphabet[random[index]&63]
	}
	salt[len(salt)-1] = '$'
	defer clear(salt)
	hashed, err := sha512_crypt.New().Generate(password, salt)
	if err != nil {
		return "", fmt.Errorf("hash cloud-init password: %w", err)
	}
	return hashed, nil
}

type configDriveLink struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	MACAddress string `json:"ethernet_mac_address"`
}

type configDriveRoute struct {
	Network string `json:"network"`
	Netmask string `json:"netmask"`
	Gateway string `json:"gateway"`
}

type configDriveNetwork struct {
	ID        string             `json:"id"`
	Link      string             `json:"link"`
	Type      string             `json:"type"`
	IPAddress string             `json:"ip_address"`
	Netmask   string             `json:"netmask"`
	Routes    []configDriveRoute `json:"routes,omitempty"`
}

const (
	configDriveUserData   = "openstack/latest/user_data"
	windowsTimezonePrefix = "#cloud-config\nset_timezone: "
)

func windowsTimezoneData(zone string) File {
	return File{Name: configDriveUserData, Content: fmt.Appendf([]byte(windowsTimezonePrefix), "%q\n", zone)}
}

func buildWindowsConfigDrive(operation nodeproto.OperationMeta, target nodeproto.ServerTarget,
	name string, requested []nodeproto.NativeProvisionNIC,
	credential *nodeproto.InitialCredential, timezone string) ([]byte, error) {
	nics := slices.Clone(requested)
	slices.SortFunc(nics, func(left, right nodeproto.NativeProvisionNIC) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	links := make([]configDriveLink, 0, len(nics))
	networks := make([]configDriveNetwork, 0, len(nics)*2)
	for _, nic := range nics {
		linkID := fmt.Sprintf("interface%d", nic.DeviceIndex)
		links = append(links, configDriveLink{ID: linkID, Type: "phy", MACAddress: nic.MAC})
		for _, address := range []struct {
			value *nodeproto.PVEIPConfig
			ipv4  bool
		}{{nic.IPv4, true}, {nic.IPv6, false}} {
			if address.value == nil {
				continue
			}
			bits := 128
			family := "ipv6"
			defaultNetwork, defaultMask := "::", "::"
			if address.ipv4 {
				bits, family, defaultNetwork, defaultMask = 32, "ipv4", "0.0.0.0", "0.0.0.0"
			}
			mask := net.IP(net.CIDRMask(int(address.value.PrefixLength), bits)).String()
			if mask == "<nil>" {
				return nil, fmt.Errorf("Windows Config Drive netmask is invalid")
			}
			network := configDriveNetwork{ID: fmt.Sprintf("network%d-%s", nic.DeviceIndex, family),
				Link: linkID, Type: family, IPAddress: address.value.Address, Netmask: mask}
			if address.value.Gateway != "" {
				network.Routes = []configDriveRoute{{Network: defaultNetwork,
					Netmask: defaultMask, Gateway: address.value.Gateway}}
			}
			networks = append(networks, network)
		}
		for _, extra := range []struct {
			family    string
			bits      int
			addresses []nodeproto.PVEIPConfig
		}{{"ipv4", 32, nic.AdditionalIPv4}, {"ipv6", 128, nic.RoutedIPv6}} {
			for index, address := range extra.addresses {
				mask := net.IP(net.CIDRMask(int(address.PrefixLength), extra.bits)).String()
				if mask == "<nil>" {
					return nil, fmt.Errorf("Windows Config Drive netmask is invalid")
				}
				networks = append(networks, configDriveNetwork{
					ID:   fmt.Sprintf("network%d-%s-%d", nic.DeviceIndex, extra.family, index+2),
					Link: linkID, Type: extra.family, IPAddress: address.Address, Netmask: mask,
				})
			}
		}
	}
	metadata, err := json.Marshal(struct {
		UUID      string `json:"uuid"`
		Name      string `json:"name"`
		Hostname  string `json:"hostname"`
		AdminPass string `json:"admin_pass,omitempty"`
	}{UUID: fmt.Sprintf("%s-%d-%s", target.ServerID, operation.BindingGeneration,
		target.IncarnationID), Name: name, Hostname: name,
		AdminPass: initialCredentialPassword(credential)})
	if err != nil {
		return nil, err
	}
	networkData, err := json.Marshal(struct {
		Links    []configDriveLink    `json:"links"`
		Networks []configDriveNetwork `json:"networks"`
	}{Links: links, Networks: networks})
	if err != nil {
		return nil, err
	}
	files := []File{
		{Name: "openstack/latest/meta_data.json", Content: metadata},
		{Name: "openstack/latest/network_data.json", Content: networkData},
	}
	if timezone != "" {
		files = append(files, windowsTimezoneData(timezone))
	}
	return EncodeISO("config-2", files)
}

func initialCredentialPassword(credential *nodeproto.InitialCredential) string {
	if credential == nil {
		return ""
	}
	return string(credential.Password)
}

// File is one bounded file within an initialization ISO.
type File struct {
	Name    string
	Content []byte
}

// EncodeISO writes a NoCloud or Config Drive volume.
func EncodeISO(label string, files []File) (seed []byte, err error) {
	writer, err := iso9660.NewWriter()
	if err != nil {
		return nil, fmt.Errorf("create OS initialization ISO writer: %w", err)
	}
	defer func() {
		if cleanupErr := writer.Cleanup(); err == nil && cleanupErr != nil {
			err = fmt.Errorf("cleanup cloud-init ISO staging: %w", cleanupErr)
			seed = nil
		}
	}()
	for _, file := range files {
		if file.Name == "" || len(file.Content) == 0 {
			return nil, fmt.Errorf("OS initialization file is invalid")
		}
		if err := writer.AddFile(bytes.NewReader(file.Content), file.Name); err != nil {
			return nil, fmt.Errorf("stage OS initialization %s: %w", file.Name, err)
		}
	}
	var output bytes.Buffer
	if err := writer.WriteTo(&output, label); err != nil {
		return nil, fmt.Errorf("write OS initialization ISO: %w", err)
	}
	if output.Len() == 0 || output.Len() > MaximumSeedSize {
		return nil, fmt.Errorf("OS initialization ISO size is invalid")
	}
	return output.Bytes(), nil
}
