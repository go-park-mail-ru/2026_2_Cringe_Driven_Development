package environmentsrpc

import (
	"context"
	"errors"
	"io"
	"testing"

	pb "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/files/v1"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	F "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain/workspacefile"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type replayClient struct {
	pb.FilesClient
	req    *pb.SubscriptionRequest
	frames []*pb.Event
}

func (c *replayClient) Subscribe(_ context.Context, req *pb.SubscriptionRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.Event], error) {
	c.req = req
	return &replayStream{frames: c.frames}, nil
}

type replayStream struct {
	grpc.ServerStreamingClient[pb.Event]
	frames []*pb.Event
}

func (s *replayStream) Recv() (*pb.Event, error) {
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	frame := s.frames[0]
	s.frames = s.frames[1:]
	return frame, nil
}

func TestScopedFileReplayPositionAndMarker(t *testing.T) {
	target := F.Target{Session: uuid.New(), Socket: "socket"}
	marker := func(seq uint64, reason string) *pb.Event {
		return &pb.Event{Workspace: workspace(target), Seq: seq, Reason: reason, Marker: &pb.Event_Replay{Replay: &pb.ReplayMarker{NextSeq: seq}}}
	}
	client := &replayClient{frames: []*pb.Event{marker(9, "socket_scoped")}}
	files := NewFiles(client)
	seq, err := files.Position(t.Context(), target)
	if err != nil || seq != 9 || client.req.After != nil {
		t.Fatalf("position %d, request %+v: %v", seq, client.req, err)
	}
	client.frames = []*pb.Event{{Workspace: workspace(target), Seq: 10, Type: "removed"}, marker(12, "socket_scoped")}
	page, err := files.ReplayScoped(t.Context(), target, seq)
	if err != nil || page.Seq != 12 || len(page.Events) != 1 || client.req.GetAfter() != 9 {
		t.Fatalf("page %+v: %v", page, err)
	}
	client.frames = []*pb.Event{marker(8, "socket_scoped")}
	if _, err = files.ReplayScoped(t.Context(), target, 9); !errors.Is(err, D.ErrProtocol) {
		t.Fatalf("backward marker: %v", err)
	}
	client.frames = []*pb.Event{marker(9, "")}
	if _, err = files.ReplayScoped(t.Context(), target, 9); !errors.Is(err, F.ErrScopedReplayUnavailable) {
		t.Fatalf("old agent: %v", err)
	}
	if _, err = files.Replay(t.Context(), target, 9); err != nil {
		t.Fatalf("legacy reader: %v", err)
	}
}
