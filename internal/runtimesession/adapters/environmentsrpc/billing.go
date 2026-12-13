package environmentsrpc

import (
	"context"
	"sync"

	pb "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/environments/v1"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
)

// Billing читает характеристики и статистику через отдельные RPC одного окружения.
type Billing struct {
	control *Control
	agent   *Agent
}

// NewBilling подключает mTLS-клиенты Workspace.
func NewBilling(control *Control, agent *Agent) *Billing {
	return &Billing{control: control, agent: agent}
}

// BillingResources сохраняет данные квоты при недоступности телеметрии.
func (b *Billing) BillingResources(ctx context.Context, s *D.Session) D.BillingResources {
	out := D.BillingResources{State: "STOPPED"}
	q := &pb.ResourcesRequest{}
	if s != nil {
		out.State = string(s.State)
		q.SessionId = s.ID.String()
	}
	var wg sync.WaitGroup
	if s != nil && s.State == D.Ready {
		wg.Go(func() {
			t := target(ctx, s.ID)
			t.IncludeWorkspaceUsage = true
			h, err := b.agent.client.Health(ctx, t)
			if err == nil && h.GetSessionId() == s.ID.String() && h.GetReady() {
				out.WorkspaceUsed = h.WorkspaceUsedBytes
				out.WorkspaceAvailable = h.WorkspaceAvailableBytes
			}
		})
	}
	r, err := b.control.client.GetResources(ctx, q)
	if err == nil {
		out.ProfileCPU, out.ProfileMemory = resourceSize(r.GetProfile())
		if s != nil && s.State.Active() && s.State != D.Stopping {
			out.CPU, out.Memory = resourceSize(r.GetAllocated())
		}
	}
	wg.Wait()
	return out
}

// resourceSize преобразует отсутствующие характеристики в JSON null.
func resourceSize(r *pb.ResourceSize) (*int, *int64) {
	if r.GetVcpuCount() <= 0 || r.GetMemoryBytes() <= 0 {
		return nil, nil
	}
	cpu, mem := int(r.VcpuCount), r.MemoryBytes
	return &cpu, &mem
}
