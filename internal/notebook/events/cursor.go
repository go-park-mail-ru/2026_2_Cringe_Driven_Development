package events

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
)

type position struct {
	Document    int64
	Runtime     int64
	Slot        int64
	File        uint64
	FileSession string
	FileReady   bool
	Comments    bool
	Owner       bool
}

type checkpoint struct {
	Version  int
	Notebook int64
	User     int64
	Share    [32]byte
	Socket   [32]byte
	Position position
}

func (s *Service) encode(req Request, pos position) string {
	cursor := checkpoint{1, req.NotebookID, req.UserID, sha256.Sum256([]byte(req.ShareToken)), sha256.Sum256([]byte(req.SocketID)), pos}
	body, _ := json.Marshal(cursor)
	return base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(s.sign(body))
}

func (s *Service) sign(body []byte) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("workspace-notebook-events-v1\x00"))
	mac.Write(body)
	return mac.Sum(nil)
}

func (s *Service) decode(req Request, token string) (position, bool) {
	cursor, ok := s.checkpoint(req, token)
	return cursor.Position, ok
}

func (s *Service) checkpoint(req Request, token string) (checkpoint, bool) {
	var cursor checkpoint
	left, right, ok := strings.Cut(token, ".")
	if !ok || len(token) > 2048 {
		return cursor, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(left)
	if err != nil {
		return cursor, false
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(right)
	if err != nil || !hmac.Equal(signature, s.sign(raw)) {
		return cursor, false
	}
	if json.Unmarshal(raw, &cursor) != nil || cursor.Version != 1 || cursor.User != req.UserID || cursor.Notebook != req.NotebookID {
		return checkpoint{}, false
	}
	return cursor, true
}
