package contracttests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// contractOps читает опубликованный JSON, не доверяя сгенерированному interface inventory.
func contractOps(t *testing.T, name string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "spec", name))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			SecuritySchemes map[string]struct {
				In string `json:"in"`
			} `json:"securitySchemes"`
		} `json:"components"`
	}
	if err = json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	result := map[string]bool{}
	if name == "openapi.json" {
		for scheme, definition := range spec.Components.SecuritySchemes {
			if scheme == "BFFSession" || definition.In == "cookie" {
				t.Errorf("browser security scheme in backend contract: %s", scheme)
			}
		}
	}
	for route, path := range spec.Paths {
		if name == "openapi.json" && (strings.HasPrefix(route, "/onlineconf/admin/") ||
			strings.HasPrefix(route, "/runtime-sessions/{id}/files/")) {
			t.Errorf("browser route in backend contract: %s", route)
		}
		for _, raw := range path {
			var op struct {
				ID string `json:"operationId"`
			}
			if json.Unmarshal(raw, &op) == nil && op.ID != "" {
				if result[op.ID] {
					t.Fatalf("duplicate operation ID %s", op.ID)
				}
				result[op.ID] = true
			}
		}
	}
	return result
}

// TestHTTPOperationOwnership гарантирует, что разделение не потеряло notebook/comments/runtime операции.
func TestHTTPOperationOwnership(t *testing.T) {
	identity := contractOps(t, "identity/openapi.json")
	workspace := contractOps(t, "workspace/openapi.json")
	legacy := contractOps(t, "openapi.json")
	onlineconf := contractOps(t, "onlineconf/openapi.json")
	const notebookEvents = "subscribeNotebookEvents"
	if !workspace[notebookEvents] || legacy[notebookEvents] {
		t.Errorf("operation %s must be declared only in Workspace", notebookEvents)
	}
	delete(workspace, notebookEvents)
	for _, op := range []string{"checkWorkspace", "workspaceCommand", "pollWorkspaceEvents", "closeWorkspaceSocket", "uploadWorkspaceChunk", "downloadWorkspaceTransfer", "exportNotebook"} {
		if !workspace[op] {
			t.Errorf("missing implemented file relay %s", op)
		}
		delete(workspace, op)
	}
	for id := range identity {
		if workspace[id] {
			t.Errorf("operation owned by two services: %s", id)
		}
		if !legacy[id] {
			t.Errorf("unknown Identity operation: %s", id)
		}
		delete(legacy, id)
	}
	for id := range workspace {
		if !legacy[id] {
			t.Errorf("unknown Workspace operation: %s", id)
		}
		delete(legacy, id)
	}
	for _, id := range []string{
		"listKeys", "createKey", "getKey",
		"updateKey", "onlineConfDeleteKey", "onlineConfResolveUser",
	} {
		if !onlineconf[id] {
			t.Errorf("missing OnlineConf operation: %s", id)
		}
	}
	if len(legacy) != 0 {
		t.Fatalf("unassigned HTTP operations: %v", legacy)
	}
}
