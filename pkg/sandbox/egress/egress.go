// Package egress pins the egress proxy image that sandbox backends start for
// a network policy (docs/network.md, images/egress).
package egress

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Repository is where .github/workflows/egress-image.yml publishes the
// image.
const Repository = "ghcr.io/ringmaster217/fctl-egress"

// DefaultImage is the published image, pinned by digest. It is empty until
// the first egress/v* tag has been pushed and its digest pinned here in a
// pull request (images/egress/README.md); until then, network policies need
// FCTL_EGRESS_IMAGE.
const DefaultImage = ""

// EnvImage overrides DefaultImage, for mirrors and for a locally built image.
const EnvImage = "FCTL_EGRESS_IMAGE"

var (
	digestRef = regexp.MustCompile(`^[a-z0-9]+(?:[._/:-][a-z0-9]+)*@sha256:[0-9a-f]{64}$`)
	imageID   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ErrNoImage means no egress image is configured.
var ErrNoImage = errors.New("no egress proxy image is configured")

// Image returns the egress image to use: FCTL_EGRESS_IMAGE when set, else
// DefaultImage. The override must be pinned: a reference with a digest
// (name@sha256:...) or a local image ID (sha256:..., as make egress-image
// prints).
func Image() (string, error) {
	return imageFrom(os.Getenv(EnvImage), DefaultImage)
}

func imageFrom(override, def string) (string, error) {
	if v := strings.TrimSpace(override); v != "" {
		if !Pinned(v) {
			return "", fmt.Errorf("%s=%q is not pinned: use name@sha256:<digest> or a local image ID sha256:<id>", EnvImage, v)
		}
		return v, nil
	}
	if def == "" {
		return "", fmt.Errorf("%w: this build of fctl has no published egress image pinned yet; build one with make egress-image and set %s to the image ID it prints", ErrNoImage, EnvImage)
	}
	return def, nil
}

// Pinned reports whether ref names one exact image.
func Pinned(ref string) bool {
	return digestRef.MatchString(ref) || imageID.MatchString(ref)
}
