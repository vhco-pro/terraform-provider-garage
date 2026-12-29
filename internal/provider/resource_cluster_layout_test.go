package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

var layoutTestNode = strings.Repeat("a", 64)

func layoutTestResource(t *testing.T, handler http.HandlerFunc) (resource.Resource, schema.Schema) {
	t.Helper()
	catalog := &GarageProvider{}
	for _, factory := range catalog.Resources(t.Context()) {
		r := factory()
		meta := resource.MetadataResponse{}
		r.Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "garage"}, &meta)
		if meta.TypeName != "garage_cluster_layout" {
			continue
		}
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		client, err := garage.NewGarageClient(server.URL, "synthetic-token")
		if err != nil {
			t.Fatal(err)
		}
		configured, ok := r.(resource.ResourceWithConfigure)
		if !ok {
			t.Fatal("cluster layout resource must accept a Garage client")
		}
		var cr resource.ConfigureResponse
		configured.Configure(t.Context(), resource.ConfigureRequest{ProviderData: client}, &cr)
		if cr.Diagnostics.HasError() {
			t.Fatal(cr.Diagnostics)
		}
		var sr resource.SchemaResponse
		r.Schema(t.Context(), resource.SchemaRequest{}, &sr)
		return r, sr.Schema
	}
	t.Fatal("provider does not expose garage_cluster_layout")
	return nil, schema.Schema{}
}

func TestClusterLayoutBatchesSafeWrites(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		capacity  types.Int64
		wantError string
		wantCalls []string
	}{
		{name: "applied", wantCalls: []string{"stage", "apply"}},
		{name: "lost reply", wantCalls: []string{"stage", "apply"}},
		{name: "parameter mismatch", wantCalls: []string{"stage", "apply"}, wantError: "confirmed"},
		{name: "conflict", wantCalls: []string{"stage", "apply"}, wantError: "confirmed"},
		{name: "redirect 307", wantCalls: []string{"stage"}, wantError: "staging"},
		{name: "redirect 308", wantCalls: []string{"stage"}, wantError: "staging"},
		{name: "stage failure", wantCalls: []string{"stage"}, wantError: "staging"},
		{name: "minimum capacity", capacity: types.Int64Value(1024), wantCalls: []string{"stage", "apply"}},
		{name: "offline promotion", capacity: types.Int64Value(1024), wantError: "connected"},
		{name: "invalid ID", wantError: "lowercase"},
		{name: "overlap", wantError: "Conflicting layout role"},
		{name: "invalid removal", wantError: "Invalid removal target"},
		{name: "changed stage", wantCalls: []string{"stage"}, wantError: "staged"},
		{name: "invalid preview", wantCalls: []string{"stage"}, wantError: "preview"},
		{name: "already staged", wantError: "staged"},
		{name: "staged parameters", wantError: "staged"},
		{name: "old Garage", wantError: "2.6.0"},
		{name: "unavailable storage", capacity: types.Int64Value(1024), wantError: "connected"},
		{name: "capacity too small", capacity: types.Int64Value(1023), wantError: "1024"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var writes []string
			staged, applied := tc.name == "already staged", false
			roles := []map[string]any{{"id": layoutTestNode, "zone": "zone-a", "tags": []string{}}}
			if tc.name == "minimum capacity" {
				roles[0]["capacity"] = 1024
			}
			status := "v2.6.0"
			if tc.name == "old Garage" {
				status = "v2.0.0"
			}
			layout := func(withRoles, withStage bool, version int) map[string]any {
				var redundancy any = "maximum"
				if tc.name == "parameter mismatch" && applied {
					redundancy = 2
				}
				ret := map[string]any{"version": version, "parameters": map[string]any{"zoneRedundancy": redundancy},
					"roles": []any{}, "stagedRoleChanges": []any{}}
				if withRoles || tc.name == "offline promotion" {
					ret["roles"] = roles
				}
				if withStage {
					ret["stagedRoleChanges"] = roles
				}
				if tc.name == "staged parameters" {
					ret["stagedParameters"] = map[string]any{"zoneRedundancy": 2}
				}
				return ret
			}
			r, s := layoutTestResource(t, func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				var response any
				switch req.URL.Path {
				case "/v2/GetClusterStatus":
					nodes := []map[string]any{{"id": strings.Repeat("b", 64), "isUp": true, "garageVersion": status}}
					if tc.name == "minimum capacity" || tc.name == "offline promotion" {
						nodes = append(nodes, map[string]any{
							"id": layoutTestNode, "isUp": tc.name == "minimum capacity", "garageVersion": status,
						})
					}
					response = map[string]any{"nodes": nodes}
				case "/v2/GetClusterLayout":
					version := 9
					if applied {
						version++
					}
					response = layout(applied, staged, version)
				case "/v2/UpdateClusterLayout":
					writes = append(writes, "stage")
					switch tc.name {
					case "redirect 307":
						http.Redirect(w, req, "/redirected-write", http.StatusTemporaryRedirect)
						return
					case "redirect 308":
						http.Redirect(w, req, "/redirected-write", http.StatusPermanentRedirect)
						return
					case "stage failure":
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					var body garage.UpdateClusterLayoutRequest
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Roles == nil || len(*body.Roles) != 1 || body.Parameters != nil {
						t.Errorf("unexpected staged request: %v", err)
					}
					staged = true
					response = layout(false, true, 9)
				case "/v2/PreviewClusterLayoutChanges":
					if tc.name == "invalid preview" {
						response = map[string]any{"error": "must not expose this upstream body"}
						break
					}
					response = map[string]any{"newLayout": layout(true, false, 10)}
					if tc.name == "changed stage" {
						staged = false
					}
				case "/v2/ApplyClusterLayout":
					writes = append(writes, "apply")
					var request garage.ApplyClusterLayoutRequest
					if err := json.NewDecoder(req.Body).Decode(&request); err != nil || request.Version != 10 {
						t.Errorf("unexpected apply version %d: %v", request.Version, err)
					}
					if tc.name == "conflict" {
						w.WriteHeader(http.StatusConflict)
						return
					}
					applied, staged = true, false
					if tc.name == "lost reply" || tc.name == "parameter mismatch" {
						panic(http.ErrAbortHandler)
					}
					response = map[string]any{"layout": layout(true, false, 10)}
				default:
					t.Errorf("unexpected API call %s", req.URL.Path)
					http.NotFound(w, req)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			})
			field, ok := s.Attributes["roles"].(schema.MapNestedAttribute)
			if !ok {
				t.Fatal("roles must be a map of nested objects")
			}
			entry, ok := field.NestedObject.Type().(types.ObjectType)
			if !ok {
				t.Fatal("role must be an object")
			}
			plan := tfsdk.Plan{Schema: s}
			id := layoutTestNode
			removals := types.SetNull(types.StringType)
			switch tc.name {
			case "invalid ID":
				id = strings.ToUpper(id)
			case "overlap":
				removals = types.SetValueMust(types.StringType, []attr.Value{types.StringValue(id)})
			case "invalid removal":
				removals = types.SetValueMust(types.StringType, []attr.Value{types.StringValue(strings.ToUpper(id))})
			}
			diags := plan.Set(t.Context(), clusterLayoutModel{
				ID: types.StringUnknown(), LayoutVersion: types.Int64Unknown(),
				Roles: types.MapValueMust(entry, map[string]attr.Value{
					id: types.ObjectValueMust(entry.AttrTypes, map[string]attr.Value{
						"zone": types.StringValue("zone-a"), "capacity": tc.capacity, "tags": types.SetNull(types.StringType),
					}),
				}),
				RemoveNodeIDs: removals,
			})
			if diags.HasError() {
				t.Fatal(diags)
			}
			out := resource.CreateResponse{State: tfsdk.State{Schema: s}}
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &out)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(writes, tc.wantCalls) {
				t.Errorf("writes %v, want %v", writes, tc.wantCalls)
			}
			if tc.wantError == "" {
				if out.Diagnostics.HasError() {
					t.Fatal(out.Diagnostics)
				}
			} else if !out.Diagnostics.HasError() || !strings.Contains(fmt.Sprint(out.Diagnostics), tc.wantError) ||
				strings.Contains(fmt.Sprint(out.Diagnostics), "must not expose") {
				t.Fatalf("want safe diagnostic containing %q, got %v", tc.wantError, out.Diagnostics)
			}
		})
	}
}
