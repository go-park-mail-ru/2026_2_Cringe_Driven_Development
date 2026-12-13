package openstack

import (
	"context"

	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/flavors"
	"github.com/gophercloud/gophercloud/v2/openstack/compute/v2/servers"
)

// ResourceSize читает flavor следующего запуска или конкретного выделенного сервера.
func (p *Provider) ResourceSize(ctx context.Context, serverID string) (int, int64, error) {
	id := p.cfg.FlavorID
	if serverID != "" {
		server, err := servers.Get(ctx, p.compute, serverID).Extract()
		if err != nil {
			return 0, 0, err
		}
		// Nova новых версий возвращает характеристики прямо в сервере.
		cpu, _ := server.Flavor["vcpus"].(float64)
		ram, _ := server.Flavor["ram"].(float64)
		if cpu > 0 && ram > 0 {
			return int(cpu), int64(ram) << 20, nil
		}
		id, _ = server.Flavor["id"].(string)
	}
	if id == "" {
		return 0, 0, nil
	}
	flavor, err := flavors.Get(ctx, p.compute, id).Extract()
	if err != nil {
		return 0, 0, err
	}
	return flavor.VCPUs, int64(flavor.RAM) << 20, nil
}
