package mcphttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
)

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func decodeRequest(body []byte) (request, *rpcError) {
	var req request
	if !json.Valid(body) {
		return req, &rpcError{-32700, "Parse error"}
	}
	body = bytes.TrimSpace(body)
	if body[0] != '{' || json.Unmarshal(body, &req) != nil || req.Version != "2.0" || req.Method == "" {
		return request{}, &rpcError{-32600, "Invalid Request"}
	}
	if len(req.ID) > 1024 {
		return request{}, &rpcError{-32600, "Request ID is too large"}
	}
	if len(req.ID) > 0 {
		kind := req.ID[0]
		if kind != '"' && kind != '-' && (kind < '0' || kind > '9') {
			return request{}, &rpcError{-32600, "Invalid Request"}
		}
	}
	return req, nil
}

func writeRPC(w http.ResponseWriter, reply response) {
	reply.Version = "2.0"
	if reply.ID == nil {
		reply.ID = json.RawMessage("null")
	}
	data, err := json.Marshal(reply)
	if err != nil || len(data) > mcp.ResponseLimit {
		data, _ = json.Marshal(response{Version: "2.0", ID: reply.ID, Error: &rpcError{-32603, "Response too large"}})
		if len(data) > mcp.ResponseLimit {
			data = []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"Response too large"}}`)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *handler) dispatch(w http.ResponseWriter, r *http.Request, req request, audit *auditEntry) {
	reply := response{ID: req.ID}
	if req.ID == nil {
		audit.result = "notification"
		if req.Method == "notifications/initialized" {
			audit.operation = req.Method
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	audit.result = "ok"
	switch req.Method {
	case "initialize":
		audit.operation = req.Method
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) != nil || params.ProtocolVersion == "" {
			reply.Error = &rpcError{-32602, "Invalid params"}
			break
		}
		reply.Result = map[string]any{"protocolVersion": ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "Cellestial", "version": h.serverVersion}}
	case "ping":
		audit.operation = req.Method
		reply.Result = struct{}{}
	case "tools/list":
		audit.operation = req.Method
		reply.Result = map[string]any{"tools": h.tools.List()}
	case "tools/call":
		audit.operation = req.Method
		h.callTool(r.Context(), req, &reply, audit)
	default:
		reply.Error = &rpcError{-32601, "Method not found"}
	}
	if reply.Error != nil {
		audit.result = "rpc_error"
	}
	writeRPC(w, reply)
}

func (h *handler) callTool(ctx context.Context, req request, reply *response, audit *auditEntry) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta"`
	}
	decoder := json.NewDecoder(bytes.NewReader(req.Params))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&call) != nil || decoder.Decode(new(any)) != io.EOF || call.Name == "" {
		reply.Error = &rpcError{-32602, "Invalid params"}
		return
	}
	known := false
	for _, tool := range h.tools.List() {
		if tool.Name == call.Name {
			known = true
			break
		}
	}
	if !known {
		reply.Error = &rpcError{-32602, "Unknown tool"}
		return
	}
	audit.operation = call.Name
	result, err := h.tools.Call(ctx, audit.grant, call.Name, call.Arguments)
	if err != nil {
		var failure mcp.OperationError
		if !errors.As(err, &failure) {
			failure = mcp.OperationError{Code: "internal_error", Message: "Operation failed"}
		}
		text, _ := json.Marshal(failure)
		result = mcp.Result{IsError: true, StructuredContent: failure, Content: []mcp.Text{{Type: "text", Text: string(text)}}}
		audit.result = failure.Code
	}
	reply.Result = result
}

type auditEntry struct {
	ctx               context.Context
	logger            *slog.Logger
	start             time.Time
	grant             oauth.Grant
	operation, result string
}

func startAudit(ctx context.Context, logger *slog.Logger) *auditEntry {
	return &auditEntry{ctx: ctx, logger: logger, start: time.Now(), operation: "mcp", result: "invalid_request"}
}

func (e *auditEntry) finish() {
	if e.logger != nil {
		e.logger.InfoContext(e.ctx, "mcp request", "client_id", e.grant.ClientID, "user_id", e.grant.UserID,
			"operation", e.operation, "result", e.result, "duration", time.Since(e.start))
	}
}
