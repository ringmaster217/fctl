package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// ErrUnsupported is a session request that needs a capability the harness's
// descriptor does not claim. Nothing ran.
var ErrUnsupported = errors.New("the harness does not support this request")

// Needs returns the capabilities req uses.
func Needs(req SessionRequest) Capabilities {
	return Capabilities{
		Resume:          req.ResumeID != "",
		MCPServers:      len(req.MCPServers) > 0,
		Skills:          len(req.Skills) > 0,
		ReasoningLevels: req.Reasoning != "",
	}
}

// CheckRequest returns an ErrUnsupported error when req needs a capability d
// lacks.
func CheckRequest(d Descriptor, req SessionRequest) error {
	if missing := d.Capabilities.Missing(Needs(req)); len(missing) > 0 {
		return fmt.Errorf("%w: harness %s does not support %s", ErrUnsupported, d.Type, strings.Join(missing, ", "))
	}
	return nil
}

// guarded checks each request against the descriptor before the adapter
// sees it, so an adapter never has to remember to refuse what it does not
// support.
type guarded struct {
	Harness
	d Descriptor
}

func (g guarded) Start(ctx context.Context, sb sandbox.Sandbox, req SessionRequest) (Session, error) {
	if err := CheckRequest(g.d, req); err != nil {
		return nil, err
	}
	return g.Harness.Start(ctx, sb, req)
}
