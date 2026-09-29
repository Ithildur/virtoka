// Package version owns the build identity and strict semantic-version rules.
package version

import (
	"errors"
	"fmt"
	"strings"

	modsemver "golang.org/x/mod/semver"
)

// Current and BundledNode are replaced by release builds through -ldflags.
// Development builds keep a valid prerelease identity so every caller can use
// the same strict comparison path.
var (
	Current     = "0.1.0-dev"
	BundledNode = "0.1.0-dev"
)

// FormatNote is the accepted public version syntax.
const FormatNote = "version format: MAJOR.MINOR.PATCH[-PRERELEASE][+BUILD] (strict SemVer without a v prefix)"

// Channel is a release discovery lane, not a mutable installation state.
type Channel string

const (
	ChannelRelease    Channel = "release"
	ChannelPrerelease Channel = "prerelease"
)

// String returns the running Panel build version.
func String() string { return strings.TrimSpace(Current) }

// NodeString returns the Node version bundled in the running Panel release.
func NodeString() string { return strings.TrimSpace(BundledNode) }

// Validate accepts strict SemVer without a leading v.
func Validate(value string) error {
	_, err := normalize(value)
	return err
}

// Newer reports whether both versions are valid and candidate has higher SemVer precedence.
func Newer(candidate, current string) bool {
	order, err := Compare(candidate, current)
	return err == nil && order > 0
}

// Compare returns -1, 0, or 1 after validating both versions.
func Compare(left, right string) (int, error) {
	leftVersion, err := normalize(left)
	if err != nil {
		return 0, fmt.Errorf("left version: %w", err)
	}
	rightVersion, err := normalize(right)
	if err != nil {
		return 0, fmt.Errorf("right version: %w", err)
	}
	return modsemver.Compare(leftVersion, rightVersion), nil
}

// ChannelFor derives the lane from SemVer prerelease metadata.
func ChannelFor(value string) (Channel, error) {
	parsed, err := normalize(value)
	if err != nil {
		return "", err
	}
	if modsemver.Prerelease(parsed) != "" {
		return ChannelPrerelease, nil
	}
	return ChannelRelease, nil
}

// ParseChannel validates a user or API supplied discovery lane.
func ParseChannel(value string) (Channel, error) {
	switch Channel(strings.TrimSpace(value)) {
	case ChannelRelease:
		return ChannelRelease, nil
	case ChannelPrerelease:
		return ChannelPrerelease, nil
	default:
		return "", fmt.Errorf("invalid release channel %q", value)
	}
}

func normalize(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || value != raw || strings.HasPrefix(value, "v") || strings.ContainsAny(value, " \t\r\n") {
		return "", errors.New(FormatNote)
	}
	core := value
	if index := strings.IndexAny(core, "-+"); index >= 0 {
		core = core[:index]
	}
	if strings.Count(core, ".") != 2 || !modsemver.IsValid("v"+value) {
		return "", errors.New(FormatNote)
	}
	return "v" + value, nil
}
