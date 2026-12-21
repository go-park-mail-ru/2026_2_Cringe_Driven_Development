package tools

import (
	"context"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
)

func (r *Registry) startRuntime(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	s, err := r.runtime.Start(ctx, g.UserID, g.NotebookID, R.StartRequest{RequestID: args["request_id"], Language: "python"})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": s.ID, "status": s.State}, nil
}

func (r *Registry) session(ctx context.Context, g oauth.Grant, id string) (R.Session, error) {
	sid, err := uuid.Parse(id)
	if err != nil || sid == uuid.Nil {
		return R.Session{}, badArguments()
	}
	s, err := r.runtime.GetSession(ctx, g.UserID, sid)
	if err == nil && s.NotebookID != g.NotebookID {
		return R.Session{}, notFound()
	}
	return s, err
}

func (r *Registry) runtimeStatus(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	s, err := r.session(ctx, g, args["session_id"])
	if err != nil {
		return nil, err
	}
	out := map[string]any{"session_id": s.ID, "status": s.State}
	if s.Reason != "" {
		out["reason"] = s.Reason
	}
	return out, nil
}

func (r *Registry) runCell(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	s, err := r.session(ctx, g, args["session_id"])
	if err != nil {
		return nil, err
	}
	x, err := r.runtime.Execute(ctx, g.UserID, s.ID, R.ExecuteRequest{ExecutionID: args["execution_id"],
		CellID: args["cell_id"], SourceHash: args["source_hash"], TimeoutSeconds: 300, RequireQuota: true})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": s.ID, "execution_id": x.ID}, nil
}

func (r *Registry) runNotebook(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	s, err := r.session(ctx, g, args["session_id"])
	if err != nil {
		return nil, err
	}
	return r.runtime.ExecuteNotebookBatch(productconfig.WithWorkspaceActor(ctx, g.UserID), g.UserID, s.ID, R.NotebookBatchRequest{
		RequestID: args["request_id"], ExpectedRevision: args["expected_revision"],
	})
}

func (r *Registry) executionStatus(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	s, err := r.session(ctx, g, args["session_id"])
	if err != nil {
		return nil, err
	}
	x, err := r.runtime.GetExecution(ctx, g.UserID, s.ID, args["execution_id"])
	if err != nil {
		return nil, err
	}
	if x.NotebookID != g.NotebookID {
		return nil, notFound()
	}
	outputs, truncated := limitOutputs(x.Outputs)
	return map[string]any{"session_id": s.ID, "execution_id": x.ID, "status": x.State,
		"outputs": outputs, "execution_count": x.ExecutionCount, "output_truncated": x.Truncated || truncated}, nil
}
