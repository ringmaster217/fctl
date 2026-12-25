package docker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

var _ sandbox.Lister = (*Backend)(nil)

// Resources implements sandbox.Lister: every container, volume and network
// with the fctl.run label.
func (b *Backend) Resources(ctx context.Context) ([]sandbox.Resource, error) {
	f := make(client.Filters).Add("label", sandbox.LabelRun)
	var out []sandbox.Resource
	cs, err := b.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		return nil, Classify(fmt.Errorf("listing containers: %w", err))
	}
	for _, c := range cs.Items {
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, sandbox.Resource{Kind: sandbox.KindContainer, Name: name, RunID: c.Labels[sandbox.LabelRun],
			Created: time.Unix(c.Created, 0).UTC(), Running: c.State == container.StateRunning})
	}
	vs, err := b.cli.VolumeList(ctx, client.VolumeListOptions{Filters: f})
	if err != nil {
		return nil, Classify(fmt.Errorf("listing volumes: %w", err))
	}
	for _, v := range vs.Items {
		created, _ := time.Parse(time.RFC3339, v.CreatedAt)
		out = append(out, sandbox.Resource{Kind: sandbox.KindVolume, Name: v.Name, RunID: v.Labels[sandbox.LabelRun],
			Created: created.UTC(), Keep: v.Labels[sandbox.LabelKeep] == "true"})
	}
	ns, err := b.cli.NetworkList(ctx, client.NetworkListOptions{Filters: f})
	if err != nil {
		return nil, Classify(fmt.Errorf("listing networks: %w", err))
	}
	for _, n := range ns.Items {
		out = append(out, sandbox.Resource{Kind: sandbox.KindNetwork, Name: n.Name, RunID: n.Labels[sandbox.LabelRun], Created: n.Created.UTC()})
	}
	return out, nil
}
