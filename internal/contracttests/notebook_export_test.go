package contracttests

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestHTTPNotebookExportFormats(t *testing.T) {
	raw, err := os.ReadFile("../../spec/workspace/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths struct {
			Export struct {
				Get struct {
					Parameters []struct {
						Name, In string
						Required bool
						Schema   struct {
							Default string
							Enum    []string
						}
					}
					Responses map[string]struct {
						Content map[string]struct {
							Schema struct {
								Type, Format string
							}
						}
					}
				}
			} `json:"/notebooks/{id}/export"`
		}
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	op := spec.Paths.Export.Get
	found := false
	for _, p := range op.Parameters {
		if p.Name != "format" {
			continue
		}
		found = true
		if p.In != "query" || p.Required || p.Schema.Default != "ipynb" ||
			!slices.Equal(p.Schema.Enum, []string{"ipynb", "pdf"}) {
			t.Errorf("unexpected export format parameter: %+v", p)
		}
	}
	if !found {
		t.Error("export has no format selector")
	}
	for _, media := range []string{"application/x-ipynb+json", "application/pdf"} {
		schema := op.Responses["200"].Content[media].Schema
		if schema.Type != "string" || schema.Format != "binary" {
			t.Errorf("export does not declare binary %s", media)
		}
	}
}
