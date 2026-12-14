package dog

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	api "github.com/relaypro-open/dog_api_golang/api"
)

func checkDiagnostic(t *testing.T, ds diag.Diagnostics, summary, detail string) {
	t.Helper()
	if !ds.HasError() || len(ds) != 1 {
		t.Fatalf("expected one error, got %v", ds)
	}
	if ds[0].Summary() != summary || ds[0].Detail() != detail {
		t.Errorf("got %q / %q, want %q / %q", ds[0].Summary(), ds[0].Detail(), summary, detail)
	}
}

func TestHostRequestDiagnostics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/host/existing" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"existing","name":"updated"}`))
			return
		}
		if req.URL.Path == "/hosts" {
			http.Error(w, "private response body", http.StatusForbidden)
			return
		}
		http.Error(w, "private response body", http.StatusNotFound)
	}))
	defer server.Close()
	p := dogProvider{dog: api.NewClient("test-token", server.URL)}
	r := &hostResource{p: p}
	ctx := t.Context()
	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	state := tfsdk.State{Schema: schema.Schema}
	if d := state.Set(ctx, &Host{ID: types.StringValue("abc123"), Name: types.StringValue("example")}); d.HasError() {
		t.Fatal(d)
	}
	plan := tfsdk.Plan{Schema: schema.Schema, Raw: state.Raw}
	t.Run("successful read", func(t *testing.T) {
		prior := tfsdk.State{Schema: schema.Schema}
		if d := prior.Set(ctx, &Host{ID: types.StringValue("existing")}); d.HasError() {
			t.Fatal(d)
		}
		resp := resource.ReadResponse{State: prior}
		r.Read(ctx, resource.ReadRequest{State: prior}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var host Host
		if d := resp.State.Get(ctx, &host); d.HasError() {
			t.Fatal(d)
		}
		if host.ID.ValueString() != "existing" || host.Name.ValueString() != "updated" {
			t.Fatalf("unexpected state: %+v", host)
		}
	})
	t.Run("transport error", func(t *testing.T) {
		client := api.NewClient("test-token", "https://example.invalid/private")
		client.Client.SetTransport(failingTransport{})
		r := &hostResource{p: dogProvider{dog: client}}
		var resp resource.ReadResponse
		r.Read(ctx, resource.ReadRequest{State: state}, &resp)
		checkDiagnostic(t, resp.Diagnostics, `Unable to read dog_host "abc123"`, "Dog API request failed: connection refused")
	})
	const missing = "Dog API returned HTTP 404 Not Found"
	t.Run("create", func(t *testing.T) {
		var resp resource.CreateResponse
		r.Create(ctx, resource.CreateRequest{Plan: plan}, &resp)
		checkDiagnostic(t, resp.Diagnostics, `Unable to create dog_host "example"`, missing)
	})
	t.Run("update", func(t *testing.T) {
		var resp resource.UpdateResponse
		r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &resp)
		checkDiagnostic(t, resp.Diagnostics, `Unable to update dog_host "abc123"`, missing)
	})
	t.Run("data source", func(t *testing.T) {
		ds := &hostDataSource{p: p}
		var schema datasource.SchemaResponse
		ds.Schema(ctx, datasource.SchemaRequest{}, &schema)
		var resp datasource.ReadResponse
		config := tfsdk.Config{Schema: schema.Schema, Raw: state.Raw}
		ds.Read(ctx, datasource.ReadRequest{Config: config}, &resp)
		checkDiagnostic(t, resp.Diagnostics, "Unable to list data.dog_host", "Dog API returned HTTP 403 Forbidden")
	})
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

func TestDataSourceEmptyResults(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				w.Write([]byte("[]"))
			}))
			defer server.Close()
			p := dogProvider{dog: api.NewClient("test-token", server.URL)}
			for _, newInstance := range p.DataSources(t.Context()) {
				ds := newInstance()
				var metadata datasource.MetadataResponse
				ds.Metadata(t.Context(), datasource.MetadataRequest{ProviderTypeName: "dog"}, &metadata)
				name := metadata.TypeName
				t.Run(name, func(t *testing.T) {
					ctx := t.Context()
					var configured datasource.ConfigureResponse
					ds.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: p.dog}, &configured)
					if configured.Diagnostics.HasError() {
						t.Fatal(configured.Diagnostics)
					}
					var schema datasource.SchemaResponse
					ds.Schema(ctx, datasource.SchemaRequest{}, &schema)
					typ := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
					fields := nullFields(typ)
					config := tfsdk.Config{Schema: schema.Schema, Raw: tftypes.NewValue(typ, fields)}
					var resp datasource.ReadResponse
					ds.Read(ctx, datasource.ReadRequest{Config: config}, &resp)
					summary, detail := "Data Error", name+" data source returned no results."
					if status == http.StatusNotFound {
						summary, detail = "Unable to list data."+name, "Dog API returned HTTP 404 Not Found"
					}
					checkDiagnostic(t, resp.Diagnostics, summary, detail)
				})
			}
		})
	}
}

func TestResourceRequestDiagnostics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Error(w, "private response body", http.StatusNotFound)
	}))
	defer server.Close()
	p := dogProvider{dog: api.NewClient("test-token", server.URL)}
	for _, newInstance := range p.Resources(t.Context()) {
		r := newInstance()
		var metadata resource.MetadataResponse
		r.Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "dog"}, &metadata)
		name := metadata.TypeName
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var configured resource.ConfigureResponse
			r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: p.dog}, &configured)
			if configured.Diagnostics.HasError() {
				t.Fatal(configured.Diagnostics)
			}
			var schema resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schema)
			typ := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
			fields := nullFields(typ)
			fields["id"] = tftypes.NewValue(tftypes.String, "abc123")
			state := tfsdk.State{Schema: schema.Schema, Raw: tftypes.NewValue(typ, fields)}
			const missing = "Dog API returned HTTP 404 Not Found"
			var read resource.ReadResponse
			r.Read(ctx, resource.ReadRequest{State: state}, &read)
			checkDiagnostic(t, read.Diagnostics, "Unable to read "+name+` "abc123"`, missing)
			var del resource.DeleteResponse
			r.Delete(ctx, resource.DeleteRequest{State: state}, &del)
			checkDiagnostic(t, del.Diagnostics, "Unable to delete "+name+` "abc123"`, missing)
		})
	}
}

func nullFields(typ tftypes.Object) map[string]tftypes.Value {
	fields := make(map[string]tftypes.Value, len(typ.AttributeTypes))
	for key, attr := range typ.AttributeTypes {
		fields[key] = tftypes.NewValue(attr, nil)
	}
	return fields
}
