package postgres

import (
	"context"
	"testing"

	environmentv1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/environments/v1"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/config"
	runtime "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime"
	runtimepg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/postgres"
	runtimegrpc "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/delivery/grpc"
	runtimeuc "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/environmentsrpc"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	UC "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/grpctest"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

// TestRuntimeHistoryAndStopIntent проверяет историю и завершение сессии с работающим runtime.
func TestRuntimeHistoryAndStopIntent(t *testing.T) {
	s, p, owner, nb := integrationStore(t)
	ctx := context.Background()
	v := newSession(owner, nb)
	v.AgentStarted = true
	v.CreateSent = true
	v, err := s.Start(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Exec(ctx, "INSERT INTO environments.runtime_environments(session_id,operation_id,language,profile,state,desired_state,agent_version) VALUES($1,$2,'python','default','READY','READY','test')", v.ID, uuid.New()); err != nil {
		t.Fatal(err)
	}
	module, err := runtime.Build(ctx, config.RuntimeConfig{Provider: "fake", SecretsKey: make([]byte, 32), MaxActive: 3, MaxConcurrentOps: 1}, p)
	if err != nil || module.Worker == nil {
		t.Fatal(module, err)
	}
	uc := UC.NewService(s, nil)
	if history, e := uc.GetSession(ctx, owner, v.ID); e != nil || history.State != D.Ready {
		t.Fatal(history, e)
	}
	if err = uc.Stop(ctx, owner, v.ID); err != nil {
		t.Fatal(err)
	}
	settings := runtimeuc.Settings{MaxActive: 3, AgentVersion: "test", Profiles: map[string]bool{"default": true}}
	control := runtimeuc.NewIntentService(runtimepg.NewRepository(p), module.Environments, settings)
	server := grpc.NewServer()
	environmentv1.RegisterControlServer(server, runtimegrpc.NewControl(control))
	conn := grpctest.Connect(t, server)
	worker := UC.NewWorker(s, environmentsrpc.NewControl(environmentv1.NewControlClient(conn)), module.Agent, nil)
	for range 7 {
		if _, err = p.Exec(ctx, "UPDATE workspace.runtime_sessions SET next_check=now() WHERE id=$1", v.ID); err != nil {
			t.Fatal(err)
		}
		l, e := s.Claim(ctx, "history-worker")
		if e != nil {
			t.Fatal(e)
		}
		if e = worker.Step(ctx, l); e != nil {
			t.Fatal(e)
		}
	}
	current, err := uc.GetSession(ctx, owner, v.ID)
	if err != nil || current.State != D.Stopped || !current.CleanupError || !current.JournalIncomplete || !current.DeleteSent {
		t.Fatal(current, err)
	}
	active, err := uc.GetActive(ctx, owner)
	if err != nil || active == nil || active.ID != v.ID || !active.CleanupError {
		t.Fatal("cleanup_pending runtime must retain user slot", active, err)
	}
	var desired string
	if err = p.QueryRow(ctx, "SELECT desired_state FROM environments.runtime_environments WHERE session_id=$1", v.ID).Scan(&desired); err != nil || desired != "DELETED" {
		t.Fatal(desired, err)
	}
}
