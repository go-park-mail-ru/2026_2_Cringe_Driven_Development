package tools

import (
	"context"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
)

func (r *Registry) startRuntime(ctx context.Context, t target, args map[string]string) (any, error) {
	s, err := r.runtime.Start(ctx, t.userID, t.notebookID, R.StartRequest{RequestID: args["request_id"], Language: "python"})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": s.ID, "status": s.State}, nil
}

func (r *Registry) session(ctx context.Context, t target, id string) (R.Session, error) {
	sid, err := uuid.Parse(id)
	if err != nil || sid == uuid.Nil {
		return R.Session{}, badArguments()
	}
	s, err := r.runtime.GetSession(ctx, t.userID, sid)
	if err == nil && s.NotebookID != t.notebookID {
		return R.Session{}, notFound()
	}
	return s, err
}

func (r *Registry) runtimeStatus(ctx context.Context, t target, args map[string]string) (any, error) {
	s, err := r.session(ctx, t, args["session_id"])
	if err != nil {
		return nil, err
	}
	out := map[string]any{"session_id": s.ID, "status": s.State}
	if s.Reason != "" {
		out["reason"] = s.Reason
	}
	return out, nil
}

func (r *Registry) runCell(ctx context.Context, t target, args map[string]string) (any, error) {
	s, err := r.session(ctx, t, args["session_id"])
	if err != nil {
		return nil, err
	}
	x, err := r.runtime.Execute(ctx, t.userID, s.ID, R.ExecuteRequest{ExecutionID: args["execution_id"],
		CellID: args["cell_id"], SourceHash: args["source_hash"], TimeoutSeconds: 300, RequireQuota: true})
	if err != nil {
		return nil, err
	}
	return map[string]any{"session_id": s.ID, "execution_id": x.ID}, nil
}

func (r *Registry) runNotebook(ctx context.Context, t target, args map[string]string) (any, error) {
	s, err := r.session(ctx, t, args["session_id"])
	if err != nil {
		return nil, err
	}
	return r.runtime.ExecuteNotebookBatch(productconfig.WithWorkspaceActor(ctx, t.userID), t.userID, s.ID, R.NotebookBatchRequest{
		RequestID: args["request_id"], ExpectedRevision: args["expected_revision"],
	})
}

func (r *Registry) executionStatus(ctx context.Context, t target, args map[string]string) (any, error) {
	s, err := r.session(ctx, t, args["session_id"])
	if err != nil {
		return nil, err
	}
	x, err := r.runtime.GetExecution(ctx, t.userID, s.ID, args["execution_id"])
	if err != nil {
		return nil, err
	}
	if x.NotebookID != t.notebookID {
		return nil, notFound()
	}
	outputs, truncated := limitOutputs(x.Outputs)
	return map[string]any{"session_id": s.ID, "execution_id": x.ID, "status": x.State,
		"outputs": outputs, "execution_count": x.ExecutionCount, "output_truncated": x.Truncated || truncated}, nil
}
