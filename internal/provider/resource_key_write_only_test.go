package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

func TestWriteOnlyKeySchema(t *testing.T) {
	t.Parallel()

	var schemaResponse resource.SchemaResponse
	NewWriteOnlyKeyResource().Schema(t.Context(), resource.SchemaRequest{}, &schemaResponse)
	for _, field := range []string{"access_key_id_wo", "secret_access_key_wo"} {
		attr, ok := schemaResponse.Schema.Attributes[field].(schema.StringAttribute)
		if !ok || !attr.WriteOnly || !attr.Required || !attr.Sensitive {
			t.Errorf("%s must be a required, sensitive write-only string", field)
		}
	}
	id, ok := schemaResponse.Schema.Attributes["id"].(schema.StringAttribute)
	if !ok || !id.Computed || id.WriteOnly {
		t.Fatal("id must be an ordinary computed string")
	}
}

func TestWriteOnlyKeyReadNeverStoresReturnedSecret(t *testing.T) {
	t.Parallel()

	const id = "GK0123456789abcdef01234567"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/GetKeyInfo" || r.URL.Query().Get("id") != id || r.URL.Query().Has("showSecretKey") {
			t.Errorf("unexpected refresh request: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accessKeyId":"GK0123456789abcdef01234567","name":"Imported key","secretAccessKey":"synthetic-unused-secret"}`))
	}))
	t.Cleanup(server.Close)
	client, err := garage.NewGarageClient(server.URL, "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	res := &WriteOnlyKeyResource{client: client.WriteOnlyKeys()}
	var schemaResponse resource.SchemaResponse
	res.Schema(t.Context(), resource.SchemaRequest{}, &schemaResponse)
	state := tfsdk.State{Schema: schemaResponse.Schema}
	diags := state.Set(t.Context(), writeOnlyKeyModel{ID: types.StringValue(id)})
	if diags.HasError() {
		t.Fatalf("seed state: %v", diags)
	}
	response := resource.ReadResponse{State: state}
	res.Read(t.Context(), resource.ReadRequest{State: state}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("read: %v", response.Diagnostics)
	}
	var read writeOnlyKeyModel
	if diags := response.State.Get(t.Context(), &read); diags.HasError() {
		t.Fatalf("inspect state: %v", diags)
	}
	if read.ID.ValueString() != id || read.Name.ValueString() != "Imported key" ||
		!read.SecretAccessKey.IsNull() || !read.AccessKeyID.IsNull() ||
		strings.Contains(response.State.Raw.String(), "synthetic-unused-secret") {
		t.Fatal("refresh must retain the ID and name and discard the returned secret")
	}
}

func TestWriteOnlyKeyCreateDoesNotRetryAnAmbiguousWrite(t *testing.T) {
	t.Parallel()

	const secret = "synthetic-private-fixture-value"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			panic(http.ErrAbortHandler)
		}
		http.Error(w, "occupied key "+secret, http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	client, err := garage.NewGarageClient(server.URL, "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	res := &WriteOnlyKeyResource{client: client.WriteOnlyKeys()}
	var schemaResponse resource.SchemaResponse
	res.Schema(t.Context(), resource.SchemaRequest{}, &schemaResponse)
	config := tfsdk.State{Schema: schemaResponse.Schema}
	diags := config.Set(t.Context(), writeOnlyKeyModel{
		AccessKeyID:     types.StringValue("GK0123456789abcdef01234567"),
		SecretAccessKey: types.StringValue(secret),
	})
	if diags.HasError() {
		t.Fatalf("seed config: %v", diags)
	}
	request := resource.CreateRequest{Config: tfsdk.Config(config)}
	for i := int32(1); i <= 2; i++ {
		state := tfsdk.State{Schema: config.Schema}
		state.RemoveResource(t.Context())
		response := resource.CreateResponse{State: state}
		res.Create(t.Context(), request, &response)
		if requests.Load() != i || !response.Diagnostics.HasError() || !response.State.Raw.IsNull() {
			t.Fatalf("attempt %d must make one request, return an error and leave state empty", i)
		}
		if strings.Contains(fmt.Sprint(response.Diagnostics), secret) {
			t.Fatal("creation failure exposed the secret")
		}
	}
}
