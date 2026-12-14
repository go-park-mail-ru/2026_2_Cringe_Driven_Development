package events

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	F "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain/workspacefile"
	J "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceevents"
	"github.com/google/uuid"
)

type testAccess struct{}

func (testAccess) EventAccess(context.Context, int64, int64, string) (bool, bool, error) {
	return true, true, nil
}

type testRuntime struct{ session D.Session }

func (r testRuntime) Active(context.Context, int64) (*D.Session, error) { return &r.session, nil }

type testJournal struct{ runtime []J.Record }

func (j *testJournal) Position(_ context.Context, key J.Stream) (J.Bounds, error) {
	if key.Kind == J.Runtime {
		return J.Bounds{Head: int64(len(j.runtime))}, nil
	}
	return J.Bounds{}, nil
}
func (j *testJournal) Replay(_ context.Context, key J.Stream, after int64) ([]J.Record, error) {
	if key.Kind == J.Runtime {
		return j.runtime[after:], nil
	}
	return nil, nil
}

type testFiles struct {
	missing atomic.Bool
	head    atomic.Uint64
	calls   chan uint64
	pages   chan F.Replay
	stopped chan struct{}
}

func (f *testFiles) Position(context.Context, int64, F.Target) (uint64, error) {
	if f.missing.Load() {
		return 0, &F.Error{Code: "resync_required", Resync: true}
	}
	return f.head.Load(), nil
}
func (f *testFiles) ReplayScoped(ctx context.Context, _ int64, _ F.Target, after uint64) (F.Replay, error) {
	f.calls <- after
	select {
	case <-ctx.Done():
		f.stopped <- struct{}{}
		return F.Replay{}, ctx.Err()
	case page := <-f.pages:
		if f.missing.Load() {
			return F.Replay{}, &F.Error{Code: "resync_required", Resync: true}
		}
		return page, nil
	}
}

func TestFilesReplayRecoversWithoutSkippingRuntime(t *testing.T) {
	sid := uuid.New()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	file := &testFiles{calls: make(chan uint64, 8), pages: make(chan F.Replay, 4), stopped: make(chan struct{}, 4)}
	file.head.Store(7)
	journal := &testJournal{}
	service := New(testAccess{}, testRuntime{D.Session{ID: sid, NotebookID: 42, State: D.Ready}}, file, journal, []byte("cursor-test-key"), time.Minute)
	req := Request{UserID: 1, NotebookID: 42, SocketID: "socket"}
	sub, err := service.Open(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	next := func(sub *Subscription, want string) Message {
		t.Helper()
		msg, nextErr := sub.Next()
		if nextErr != nil || msg.Type != want {
			t.Fatalf("got %+v (%v), want %s", msg, nextErr, want)
		}
		sub.Accept(msg)
		return msg
	}
	start := next(sub, "resync_required")
	file.pages <- F.Replay{Seq: 9, Events: []F.Event{{Type: "transfer_updated", Seq: 8, Generation: sid.String()}}}
	got := next(sub, "files.changed")
	if *got.Seq != 9 || got.Events[0].Seq != 8 {
		t.Fatal(got)
	}
	sub.Close()
	if from := <-file.calls; from != 7 {
		t.Fatalf("file start %d, want 7", from)
	}

	journal.runtime = append(journal.runtime, J.Record{Seq: 1, Type: "runtime.changed", SessionID: &sid})
	req.Cursor = got.Cursor
	if first, _ := service.decode(req, start.Cursor); first.Runtime != 0 {
		t.Fatal(first)
	}
	reopened, err := service.Open(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	file.missing.Store(true)
	file.pages <- F.Replay{}
	var runtimeSeen bool
	for range 2 {
		msg, err := reopened.Next()
		if err != nil {
			t.Fatal(err)
		}
		reopened.Accept(msg)
		if msg.Type == "runtime.changed" {
			runtimeSeen = true
		}
		if msg.Type == "resync_required" && msg.Scopes[2] != "runtime" {
			t.Fatal(msg)
		}
	}
	if !runtimeSeen {
		t.Fatal("file resync skipped runtime position")
	}
	if from := <-file.calls; from != 9 {
		t.Fatalf("file reconnect %d, want 9", from)
	}

	file.head.Store(20)
	file.missing.Store(false)
	next(reopened, "resync_required")
	done := make(chan error, 1)
	go func() { _, err := reopened.Next(); done <- err }()
	select {
	case seq := <-file.calls:
		if seq != 20 {
			t.Fatalf("reopened at %d, want 20", seq)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	<-done
	reopened.Close()
	select {
	case <-file.stopped:
	default:
		t.Fatal("file reader did not stop with the HTTP context")
	}
}
