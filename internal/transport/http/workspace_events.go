package httptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/events"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
	"github.com/gorilla/mux"
)

const notebookEventsRoute = BaseURL + "/notebooks/{id}/events"

// IsNotebookEventsRequest распознаёт маршрут для выбора бюджета потокового ответа.
func IsNotebookEventsRequest(r *http.Request) bool {
	after, ok := strings.CutPrefix(r.URL.Path, BaseURL+"/notebooks/")
	id, okSuffix := strings.CutSuffix(after, "/events")
	return r.Method == http.MethodPost && ok && okSuffix && id != "" && !strings.Contains(id, "/")
}

// NewNotebookEventsHandler отдаёт события Workspace до отмены запроса или shutdown.
func NewNotebookEventsHandler(shutdown context.Context, service *events.Service, writeTimeout time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(mux.Vars(r)["id"], 10, 64)
		if err != nil || id <= 0 {
			invalidEventsRequest(w)
			return
		}
		principal, ok := authn.FromContext(r.Context())
		if !ok || principal.UserID <= 0 {
			httperr.Write(w, http.StatusUnauthorized, api.ErrorCodeUnauthorized, "authentication required")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || !acceptsEventStream(r.Header.Values("Accept")) {
			invalidEventsRequest(w)
			return
		}
		req, err := decodeEventsRequest(w, r)
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				httperr.Write(w, http.StatusRequestEntityTooLarge, api.ErrorCodeValidationError, "subscription body too large")
			} else {
				invalidEventsRequest(w)
			}
			return
		}
		req.NotebookID, req.UserID = id, principal.UserID
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(shutdown, cancel)
		defer stop()
		if !principal.ExpiresAt.IsZero() {
			var expire context.CancelFunc
			ctx, expire = context.WithDeadline(ctx, principal.ExpiresAt)
			defer expire()
		}
		sub, err := service.Open(ctx, req)
		if err != nil {
			switch {
			case errors.Is(err, usecase.ErrNotebookNotFound):
				httperr.NotFound(w, r)
			case errors.Is(err, context.DeadlineExceeded):
				httperr.Write(w, http.StatusGatewayTimeout, "deadline_exceeded", "subscription setup timed out")
			case !httperr.WriteRPC(w, err):
				httperr.Write(w, http.StatusServiceUnavailable, "dependency_unavailable", "subscription unavailable")
			}
			return
		}
		defer sub.Close()
		controller := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		if !setEventsWriteDeadline(controller, time.Now().Add(writeTimeout)) {
			return
		}
		w.WriteHeader(http.StatusOK)
		if controller.Flush() != nil || !setEventsWriteDeadline(controller, time.Time{}) {
			return
		}
		for ctx.Err() == nil {
			msg, err := sub.Next()
			if err != nil {
				return
			}
			current, err := sub.Current()
			if err != nil {
				return
			}
			if !current {
				continue
			}
			if !setEventsWriteDeadline(controller, time.Now().Add(writeTimeout)) {
				return
			}
			if err = writeEventFrame(w, msg); err != nil {
				return
			}
			if err = controller.Flush(); err != nil {
				return
			}
			sub.Accept(msg)
			// Освободите дедлайн между кадрами, включая длительную тишину.
			if !setEventsWriteDeadline(controller, time.Time{}) {
				return
			}
		}
	})
}

func setEventsWriteDeadline(controller *http.ResponseController, deadline time.Time) bool {
	err := controller.SetWriteDeadline(deadline)
	return err == nil || errors.Is(err, http.ErrNotSupported)
}

func acceptsEventStream(values []string) bool {
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			media, params, err := mime.ParseMediaType(strings.TrimSpace(item))
			if err != nil || media != "text/event-stream" {
				continue
			}
			if q, ok := params["q"]; ok {
				quality, err := strconv.ParseFloat(q, 64)
				if err != nil || !(quality > 0 && quality <= 1) {
					continue
				}
			}
			return true
		}
	}
	return false
}

func decodeEventsRequest(w http.ResponseWriter, r *http.Request) (events.Request, error) {
	var req events.Request
	var raw map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if err := decoder.Decode(&raw); err != nil {
		return req, err
	}
	invalid := errors.New("invalid subscription body")
	if raw == nil {
		return req, invalid
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		if err == nil {
			err = invalid
		}
		return req, err
	}
	for field, value := range raw {
		var str string
		if json.Unmarshal(value, &str) != nil || str == "" {
			return req, invalid
		}
		switch field {
		case "cursor":
			req.Cursor = str
		case "socketId":
			if !observability.ValidRequestID(str) {
				return req, invalid
			}
			req.SocketID = str
		case "shareToken":
			if len(str) < 22 || !observability.ValidRequestID(str) || strings.Contains(str, ".") {
				return req, invalid
			}
			req.ShareToken = str
		default:
			return req, invalid
		}
	}
	return req, nil
}

func invalidEventsRequest(w http.ResponseWriter) {
	httperr.Write(w, http.StatusBadRequest, api.ErrorCodeValidationError, "invalid subscription request")
}

func writeEventFrame(w io.Writer, msg events.Message) error {
	if msg.Type == "" {
		_, err := io.WriteString(w, ": heartbeat\n\n")
		return err
	}
	var frame bytes.Buffer
	frame.WriteString("data: ")
	if err := json.NewEncoder(&frame).Encode(msg); err != nil {
		return err
	}
	frame.WriteByte('\n')
	_, err := w.Write(frame.Bytes())
	return err
}
