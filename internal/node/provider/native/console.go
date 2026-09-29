package native

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	libvirt "github.com/digitalocean/go-libvirt"
)

// ConsoleCredentials reads the existing credential without opening a VNC socket
// or changing the VM. The protected libvirt definition remains its only owner.
func (driver *Driver) ConsoleCredentials(ctx context.Context, request nodeproto.ConsoleOpenRequest) (nodeproto.ConsoleOpenResponse, error) {
	if request.Validate() != nil || request.Target.Native == nil {
		return nodeproto.ConsoleOpenResponse{}, provider.ErrInvalidTarget
	}
	response := nodeproto.ConsoleOpenResponse{Target: request.Target, BindingGeneration: request.BindingGeneration}
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, _, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		response.Password, err = session.VNCCredential(ref)
		return err
	})
	if err != nil {
		return nodeproto.ConsoleOpenResponse{}, err
	}
	if err := response.Validate(); err != nil {
		return nodeproto.ConsoleOpenResponse{}, err
	}
	return response, nil
}

func vncDefinition(document string) (string, *graphicsXML, error) {
	if len(document) == 0 || len(document) > maximumDomainXMLBytes {
		return "", nil, fmt.Errorf("libvirt VNC document is invalid")
	}
	var parsed struct {
		XMLName xml.Name `xml:"domain"`
		UUID    string   `xml:"uuid"`
		Devices struct {
			Graphics []graphicsXML `xml:"graphics"`
		} `xml:"devices"`
	}
	if err := xml.Unmarshal([]byte(document), &parsed); err != nil {
		return "", nil, fmt.Errorf("libvirt VNC graphics are invalid")
	}
	if len(parsed.Devices.Graphics) != 1 || parsed.Devices.Graphics[0].Type != "vnc" {
		return parsed.UUID, nil, nil
	}
	return parsed.UUID, &parsed.Devices.Graphics[0], nil
}

func vncUsesSocket(graphics *graphicsXML) bool {
	return len(graphics.Listeners) == 1 && graphics.Listeners[0].Type == "socket"
}

// libvirt owns the credential in its protected domain definition. Ordinary XML
// reads omit it, so redefining an existing domain must retain the saved value.
// Only a newly enabled VNC service gets a new password; opening a Console never
// calls this path. Recovery archives may already supply the saved credential.
func (session *libvirtSession) prepareVNCDefinition(document string) (string, error) {
	uuid, graphics, err := vncDefinition(document)
	if err != nil || graphics == nil || graphics.Password != "" {
		return document, err
	}
	ref, err := session.libvirtDomain(DomainRef{UUID: uuid})
	if err != nil {
		return "", err
	}
	current, err := session.client.DomainGetXMLDesc(ref, libvirt.DomainXMLInactive|libvirt.DomainXMLSecure)
	if err != nil && !libvirt.IsNotFound(err) {
		return "", fmt.Errorf("read saved VNC credential: %w", err)
	}
	if err == nil {
		_, saved, err := vncDefinition(current)
		if err != nil {
			return "", err
		}
		if saved != nil && saved.Password != "" {
			return writeVNCCredential(document, saved.Password, saved.PasswordValidTo)
		}
	}
	if vncUsesSocket(graphics) {
		return document, nil
	}
	var random [6]byte
	rand.Read(random[:])
	return writeVNCCredential(document, base64.RawURLEncoding.EncodeToString(random[:]), "")
}

func (session *libvirtSession) prepareMigrationVNC(live, persistent string) (string, string, error) {
	live, err := session.prepareVNCDefinition(live)
	if err != nil {
		return "", "", err
	}
	_, graphics, err := vncDefinition(live)
	if err != nil || graphics == nil || vncUsesSocket(graphics) && graphics.Password == "" {
		return live, persistent, err
	}
	persistent, err = writeVNCCredential(persistent, graphics.Password, graphics.PasswordValidTo)
	return live, persistent, err
}

// Preserve the complete domain and graphics device while supplying only the
// VNC authentication attributes at the definition boundary.
func writeVNCCredential(document, password, expires string) (string, error) {
	decoder := xml.NewDecoder(strings.NewReader(document))
	var output bytes.Buffer
	encoder := xml.NewEncoder(&output)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "graphics" {
			for _, attr := range start.Attr {
				if attr.Name.Local == "type" && attr.Value == "vnc" {
					start.Attr = removeXMLAttributes(start.Attr, "passwd", "passwdValidTo")
					setXMLAttribute(&start, "passwd", password)
					if expires != "" {
						setXMLAttribute(&start, "passwdValidTo", expires)
					}
					break
				}
			}
			token = start
		}
		if err := encodeDomainToken(encoder, token); err != nil {
			return "", err
		}
	}
	if err := encoder.Flush(); err != nil {
		return "", err
	}
	if output.Len() > maximumDomainXMLBytes {
		return "", fmt.Errorf("libvirt VNC definition is oversized")
	}
	return output.String(), nil
}
