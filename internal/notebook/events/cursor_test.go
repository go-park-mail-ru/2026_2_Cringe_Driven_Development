package events

import "testing"

func TestCursorContextAndIntegrity(t *testing.T) {
	service := &Service{key: []byte("workspace-integrity-test-key")}
	request := Request{NotebookID: 42, UserID: 11, ShareToken: "secret", SocketID: "test-socket"}
	position := position{Document: 1, Runtime: 18, File: 7}
	token := service.encode(request, position)
	got, ok := service.decode(request, token)
	if !ok || got != position {
		t.Fatalf("got %+v, %v", got, ok)
	}
	other := request
	other.UserID++
	if _, ok = service.decode(other, token); ok {
		t.Fatal("another user accepted")
	}
	if _, ok = service.decode(request, token+"x"); ok {
		t.Fatal("changed cursor accepted")
	}
}
