package nikon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"gopkg.in/yaml.v3"
)

// The request must have exactly the fields in specification/openapi.yaml, both
// for new logins and for ones saved before upload_source_id_list was required.
func TestListRequestMatchesSpec(t *testing.T) {
	raw, err := os.ReadFile("../../../specification/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct {
				Required   []string
				Properties map[string]any
			}
		}
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	schema := spec.Components.Schemas["ListRequest"]
	if len(schema.Required) == 0 {
		t.Fatal("ListRequest not found in the spec")
	}

	oldLogin := defaultListBody("SE")
	delete(oldLogin, "upload_source_id_list")
	for name, base := range map[string]map[string]interface{}{
		"new login": defaultListBody("SE"),
		"old login": oldLogin,
	} {
		t.Run(name, func(t *testing.T) {
			var sent map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&sent)
				_, _ = w.Write([]byte(`{"item_info":{"item_list":[]}}`))
			}))
			defer srv.Close()
			f := &Fs{opt: Options{ListURL: srv.URL}, listBody: base}
			if _, err := f.fetchPage(context.Background(), 1); err != nil {
				t.Fatal(err)
			}
			for _, field := range schema.Required {
				if _, ok := sent[field]; !ok {
					t.Errorf("missing required field %q", field)
				}
			}
			for field := range sent {
				if _, ok := schema.Properties[field]; !ok {
					t.Errorf("field %q is not in the spec", field)
				}
			}
		})
	}
}
