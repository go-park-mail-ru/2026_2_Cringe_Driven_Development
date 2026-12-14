// Package events координирует чтение журналов блокнота для SSE.
package events

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	F "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain/workspacefile"
	J "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceevents"
	"github.com/google/uuid"
)

const pollInterval = 500 * time.Millisecond

// Request связывает позицию с аутентифицированным пользователем и контекстом вкладки.
type Request struct {
	NotebookID int64
	UserID     int64
	ShareToken string
	SocketID   string
	Cursor     string
}

// Message содержит JSON-кадр либо пустой Type для heartbeat.
type Message struct {
	Type       string    `json:"type"`
	NotebookID int64     `json:"notebookId"`
	Cursor     string    `json:"cursor"`
	CellID     string    `json:"cellId,omitempty"`
	SessionID  string    `json:"sessionId,omitempty"`
	Events     []F.Event `json:"events,omitempty"`
	Seq        *uint64   `json:"seq,omitempty"`
	Scopes     []string  `json:"scopes,omitempty"`
}

type accessStore interface {
	EventAccess(context.Context, int64, int64, string) (owner, comments bool, err error)
}
type runtimeStore interface {
	Active(context.Context, int64) (*D.Session, error)
}
type fileStore interface {
	Position(context.Context, int64, F.Target) (uint64, error)
	ReplayScoped(context.Context, int64, F.Target, uint64) (F.Replay, error)
}
type journal interface {
	Position(context.Context, J.Stream) (J.Bounds, error)
	Replay(context.Context, J.Stream, int64) ([]J.Record, error)
}

// Service собирает источники событий Workspace. heartbeat задаёт интервал тишины.
type Service struct {
	access    accessStore
	runtime   runtimeStore
	files     fileStore
	journal   journal
	key       []byte
	heartbeat time.Duration
}

// New связывает журналы и текущую проверку доступа. Ключ копируется при создании.
func New(access accessStore, runtime runtimeStore, files fileStore, journal journal, key []byte, heartbeat time.Duration) *Service {
	return &Service{access, runtime, files, journal, append([]byte(nil), key...), heartbeat}
}

type fileResult struct {
	page F.Replay
	err  error
}

// Subscription владеет отменяемым читателем файлового журнала.
type Subscription struct {
	service     *Service
	request     Request
	ctx         context.Context
	cancel      context.CancelFunc
	pos         position
	fileMissing bool
	pending     bool
	nextStream  int
	heartbeatAt time.Time
	probeAt     time.Time
	file        <-chan fileResult
	fileCancel  context.CancelFunc
	readers     sync.WaitGroup
}

func (s *Subscription) streams() [3]J.Stream {
	return [3]J.Stream{
		{Kind: J.Documents, ID: s.request.NotebookID},
		{Kind: J.Runtime, ID: s.request.UserID, NotebookID: s.request.NotebookID},
		{Kind: J.Slot, ID: s.request.UserID},
	}
}

func (s *Subscription) offsets() [3]*int64 {
	return [3]*int64{&s.pos.Document, &s.pos.Runtime, &s.pos.Slot}
}

// Open проверяет доступ и захватывает позиции до первого ответа клиенту.
func (s *Service) Open(ctx context.Context, req Request) (*Subscription, error) {
	ctx, cancel := context.WithCancel(ctx)
	sub := &Subscription{service: s, request: req, ctx: ctx, cancel: cancel, heartbeatAt: time.Now().Add(s.heartbeat)}
	checkpoint, valid := s.checkpoint(req, req.Cursor)
	sub.pos = checkpoint.Position
	owner, comments, err := s.access.EventAccess(ctx, req.NotebookID, req.UserID, req.ShareToken)
	if err != nil {
		cancel()
		return nil, err
	}
	sub.pos.Owner, sub.pos.Comments = owner, comments
	for i, stream := range sub.streams() {
		offset := sub.offsets()[i]
		if stream.Kind == J.Runtime && !owner {
			*offset = 0
			continue
		}
		reset := !valid ||
			stream.Kind == J.Documents && (checkpoint.Position.Comments != comments || checkpoint.Share != sha256.Sum256([]byte(req.ShareToken))) ||
			stream.Kind == J.Runtime && checkpoint.Position.Owner != owner
		bounds, positionErr := s.journal.Position(ctx, stream)
		if positionErr != nil {
			cancel()
			return nil, positionErr
		}
		if reset || *offset < bounds.Floor || *offset > bounds.Head {
			*offset = bounds.Head
			sub.pending = true
		}
	}
	if !valid || checkpoint.Socket != sha256.Sum256([]byte(req.SocketID)) {
		sub.pos.FileSession = ""
		sub.pos.FileReady = false
		sub.pos.File = 0
		sub.pending = true
	}
	if err = sub.refreshFile(); err != nil {
		cancel()
		return nil, err
	}
	return sub, nil
}

func (s *Subscription) fileScope() bool { return s.pos.FileReady || s.fileMissing }

func (s *Subscription) scopes() []string {
	scopes := []string{"document"}
	if s.pos.Comments {
		scopes = append(scopes, "comments")
	}
	if s.pos.Owner {
		scopes = append(scopes, "runtime")
	}
	if s.fileScope() {
		scopes = append(scopes, "files")
	}
	return append(scopes, "slot")
}

// RefreshAccess проверяет общие права непосредственно перед записью кадра.
// При смене областей переустанавливает их позиции и запрашивает новые снимки.
func (s *Subscription) RefreshAccess() (bool, error) {
	owner, comments, err := s.service.access.EventAccess(s.ctx, s.request.NotebookID, s.request.UserID, s.request.ShareToken)
	if err != nil {
		return false, err
	}
	changed := owner != s.pos.Owner || comments != s.pos.Comments
	if !changed {
		return false, nil
	}
	if comments != s.pos.Comments {
		bounds, err := s.service.journal.Position(s.ctx, s.streams()[0])
		if err != nil {
			return false, err
		}
		s.pos.Document = bounds.Head
	}
	if owner != s.pos.Owner {
		s.pos.Runtime = 0
		if owner {
			bounds, err := s.service.journal.Position(s.ctx, s.streams()[1])
			if err != nil {
				return false, err
			}
			s.pos.Runtime = bounds.Head
		}
	}
	s.pos.Owner, s.pos.Comments = owner, comments
	s.pending = true
	return true, s.refreshFile()
}

func (s *Subscription) refreshFile() error {
	var sessionID string
	if s.pos.Owner && s.request.SocketID != "" {
		session, err := s.service.runtime.Active(s.ctx, s.request.UserID)
		if err != nil {
			return err
		}
		if session != nil && session.NotebookID == s.request.NotebookID && session.State == D.Ready {
			sessionID = session.ID.String()
		}
	}
	if sessionID != s.pos.FileSession {
		s.stopReader()
		s.pos.FileSession = sessionID
		s.fileMissing = false
		s.pos.FileReady = false
		s.pos.File = 0
		s.probeAt = time.Time{}
		s.pending = true
	}
	if sessionID == "" || s.pos.FileReady || time.Now().Before(s.probeAt) {
		return nil
	}

	s.probeAt = time.Now().Add(time.Second)
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	seq, err := s.service.files.Position(ctx, s.request.UserID, s.target())
	if err != nil {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		if missingSocket(err) {
			if !s.fileMissing {
				s.fileMissing = true
				s.pending = true
			}
			return nil
		}
		if errors.Is(err, F.ErrScopedReplayUnavailable) {
			s.fileMissing = false
			s.probeAt = time.Now().Add(10 * time.Second)
			return nil
		}
		if retryFile(err) || errors.Is(err, D.ErrWorkspaceClosed) || errors.Is(err, D.ErrNotFound) {
			s.probeAt = time.Now().Add(3 * time.Second)
			return nil
		}
		return err
	}
	s.pos.File = seq
	s.pos.FileReady = true
	s.fileMissing = false
	s.probeAt = time.Time{}
	s.pending = true
	return nil
}

func (s *Subscription) target() F.Target {
	return F.Target{Session: uuid.MustParse(s.pos.FileSession), Socket: s.request.SocketID}
}

func (s *Subscription) readFiles() {
	if !s.pos.FileReady || s.file != nil || time.Now().Before(s.probeAt) {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	results := make(chan fileResult, 1)
	target, after := s.target(), s.pos.File
	s.file, s.fileCancel = results, cancel
	s.readers.Go(func() {
		defer cancel()
		page, err := s.service.files.ReplayScoped(ctx, s.request.UserID, target, after)
		results <- fileResult{page, err}
	})
}

func (s *Subscription) stopReader() {
	if s.fileCancel != nil {
		s.fileCancel()
	}
	s.file, s.fileCancel = nil, nil
}

func missingSocket(err error) bool {
	var fileErr *F.Error
	return errors.As(err, &fileErr) && fileErr.Code == "resync_required"
}

func retryFile(err error) bool {
	var fileErr *F.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, D.ErrUnavailable) ||
		errors.As(err, &fileErr) && (fileErr.Retryable || fileErr.Code == "runtime_not_ready")
}

func (s *Subscription) fileMessage(result fileResult) (Message, error) {
	s.stopReader()
	if result.err != nil {
		switch {
		case missingSocket(result.err), errors.Is(result.err, F.ErrScopedReplayUnavailable),
			errors.Is(result.err, D.ErrWorkspaceClosed), errors.Is(result.err, D.ErrNotFound):
			s.pos.FileReady = false
			s.pos.File = 0
			s.fileMissing = missingSocket(result.err)
			s.pending = true
			s.probeAt = time.Now().Add(time.Second)
			return Message{}, nil
		case retryFile(result.err):
			s.probeAt = time.Now().Add(time.Second)
			return Message{}, nil
		default:
			return Message{}, result.err
		}
	}
	for _, event := range result.page.Events {
		if event.Type == "resync_required" && !event.Resync && event.Path == "" && event.Reason == "" {
			s.pos.File = result.page.Seq
			s.pending = true
			return Message{}, nil
		}
	}
	pos := s.pos
	pos.File = result.page.Seq
	if len(result.page.Events) == 0 {
		s.pos = pos
		return Message{}, nil
	}
	seq := result.page.Seq
	return s.message(Message{Type: "files.changed", SessionID: pos.FileSession, Events: result.page.Events, Seq: &seq}, pos), nil
}

func (s *Subscription) databaseMessage() (Message, error) {
	for offset := 0; offset < 3; offset++ {
		index := (s.nextStream + offset) % 3
		stream := s.streams()[index]
		if stream.Kind == J.Runtime && !s.pos.Owner {
			continue
		}
		cursor := s.offsets()[index]
		page, err := s.service.journal.Replay(s.ctx, stream, *cursor)
		if errors.Is(err, J.ErrHistory) {
			bounds, positionErr := s.service.journal.Position(s.ctx, stream)
			if positionErr != nil {
				return Message{}, positionErr
			}
			*cursor = bounds.Head
			s.pending = true
			return Message{}, nil
		}
		if err != nil {
			return Message{}, err
		}
		for _, record := range page {
			if record.Type == "comments.changed" && !s.pos.Comments {
				*cursor = record.Seq
				continue
			}
			pos := s.pos
			switch stream.Kind {
			case J.Documents:
				pos.Document = record.Seq
			case J.Runtime:
				pos.Runtime = record.Seq
			case J.Slot:
				pos.Slot = record.Seq
			}
			msg := Message{Type: record.Type, CellID: record.CellID}
			if record.SessionID != nil {
				msg.SessionID = record.SessionID.String()
			}
			s.nextStream = (index + 1) % 3
			return s.message(msg, pos), nil
		}
	}
	return Message{}, nil
}

func (s *Subscription) message(msg Message, pos position) Message {
	msg.NotebookID = s.request.NotebookID
	msg.Cursor = s.service.encode(s.request, pos)
	return msg
}

// Next ждёт уведомление или heartbeat. Вызывается одним HTTP-читателем.
func (s *Subscription) Next() (Message, error) {
	delay := time.NewTicker(pollInterval)
	defer delay.Stop()
	for {
		if _, err := s.RefreshAccess(); err != nil {
			return Message{}, err
		}
		if err := s.refreshFile(); err != nil {
			return Message{}, err
		}
		if s.pending {
			return s.message(Message{Type: "resync_required", Scopes: s.scopes()}, s.pos), nil
		}
		s.readFiles()
		select {
		case result := <-s.file:
			msg, err := s.fileMessage(result)
			if err != nil || msg.Type != "" {
				return msg, err
			}
			if s.pending {
				continue
			}
		default:
		}
		msg, err := s.databaseMessage()
		if err != nil || msg.Type != "" {
			return msg, err
		}
		if s.pending {
			continue
		}
		if !time.Now().Before(s.heartbeatAt) {
			return Message{}, nil
		}
		select {
		case <-s.ctx.Done():
			return Message{}, s.ctx.Err()
		case result := <-s.file:
			msg, err := s.fileMessage(result)
			if err != nil || msg.Type != "" {
				return msg, err
			}
		case <-delay.C:
		}
	}
}

// Accept фиксирует позицию кадра после сброса HTTP-буфера.
func (s *Subscription) Accept(msg Message) {
	if msg.Type != "" {
		pos, ok := s.service.decode(s.request, msg.Cursor)
		if ok {
			s.pos = pos
		}
	}
	if msg.Type == "resync_required" {
		s.pending = false
	}
	s.heartbeatAt = time.Now().Add(s.service.heartbeat)
}

// Close отменяет активное чтение. Файловый сокет остаётся у клиента.
func (s *Subscription) Close() {
	s.cancel()
	s.stopReader()
	s.readers.Wait()
}

// Current перепроверяет области перед отправкой подготовленного кадра.
func (s *Subscription) Current() (bool, error) {
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	before, hadFiles := s.pos, s.fileScope()
	if _, err := s.RefreshAccess(); err != nil {
		return false, err
	}
	if err := s.refreshFile(); err != nil {
		return false, err
	}
	return before == s.pos && hadFiles == s.fileScope(), nil
}
