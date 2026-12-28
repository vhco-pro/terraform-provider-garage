package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func lifecycleTestPolicy(t *testing.T, model tfsdk.State, actions string) tfsdk.State {
	t.Helper()
	field, ok := model.Schema.(schema.Schema).Attributes["lifecycle_rules"].(schema.ListNestedAttribute)
	if !ok {
		t.Fatal("garage_bucket needs an optional ordered lifecycle_rules attribute")
	}
	state := corsTestState(t, model, false)
	element, ok := field.NestedObject.Type().(types.ObjectType)
	if !ok {
		t.Fatal("lifecycle rules must be objects")
	}
	var rules []attr.Value
	if actions != "" {
		nestedAttributes := func(name string) map[string]attr.Type {
			nested, ok := element.AttrTypes[name].(types.ObjectType)
			if !ok {
				t.Fatalf("lifecycle %s must be an object", name)
			}
			return nested.AttrTypes
		}
		days := types.Int64Value(7)
		if actions == "invalid" {
			days = types.Int64Value(0)
		}
		rules = append(rules, types.ObjectValueMust(element.AttrTypes, map[string]attr.Value{
			"id": types.StringNull(), "enabled": types.BoolValue(true),
			"filter": types.ObjectNull(nestedAttributes("filter")),
			"expiration": types.ObjectValueMust(nestedAttributes("expiration"), map[string]attr.Value{
				"days": days, "date": types.StringNull(),
			}),
			"abort_incomplete_multipart_upload": types.ObjectNull(nestedAttributes("abort_incomplete_multipart_upload")),
		}))
	}
	if diags := state.SetAttribute(t.Context(), path.Root("lifecycle_rules"), types.ListValueMust(element, rules)); diags.HasError() {
		t.Fatal(diags)
	}
	return state
}

func TestBucketLifecycleRefusesUnsupportedWrites(t *testing.T) {
	t.Parallel()
	for _, check := range []struct {
		name, version, diagnostic string
		denied                    bool
	}{
		{name: "old", version: "2.0.0", diagnostic: "2.6.0"},
		{name: "unknown", version: "unknown", diagnostic: "incompatible version"},
		{name: "denied", denied: true, diagnostic: "GetClusterStatus"},
	} {
		for _, action := range []string{"", "expire", "invalid"} {
			t.Run(check.name+"/"+action, func(t *testing.T) {
				var reads atomic.Int32
				bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v2/GetClusterStatus" {
						t.Errorf("lifecycle validation allowed %s", r.URL.Path)
						http.Error(w, "unexpected call", http.StatusBadRequest)
						return
					}
					reads.Add(1)
					if check.denied {
						http.Error(w, "permission denied", http.StatusForbidden)
						return
					}
					corsTestJSON(t, w, fmt.Sprintf(`{"nodes":[{"id":"test-node","isUp":true,"garageVersion":%q}]}`, check.version))
				})
				plan := lifecycleTestPolicy(t, empty, action)
				prior := corsTestState(t, empty, false)
				created := resource.CreateResponse{State: empty}
				bucket.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(plan)}, &created)
				updated := resource.UpdateResponse{State: prior}
				bucket.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan(plan)}, &updated)
				want, count := check.diagnostic, int32(2)
				if action == "invalid" {
					want, count = "days", 0
				}
				for _, response := range []string{fmt.Sprint(created.Diagnostics), fmt.Sprint(updated.Diagnostics)} {
					if !strings.Contains(response, want) {
						t.Errorf("expected diagnostic containing %q, got %s", want, response)
					}
				}
				if got := reads.Load(); got != count {
					t.Errorf("GetClusterStatus called %d times, want %d", got, count)
				}
			})
		}
	}
}

func TestBucketLifecycleRejectsAbsentReadbackFromOldGarage(t *testing.T) {
	t.Parallel()
	bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/GetBucketInfo":
			corsTestJSON(t, w, corsTestResponse())
		case "/v2/GetClusterStatus":
			corsTestJSON(t, w, `{"nodes":[{"id":"test-node","isUp":true,"garageVersion":"2.0.0"}]}`)
		default:
			t.Errorf("unexpected bucket request: %s", r.URL.Path)
			http.Error(w, "unexpected call", http.StatusBadRequest)
		}
	})
	for _, action := range []string{"", "expire"} {
		prior := lifecycleTestPolicy(t, empty, action)
		response := resource.ReadResponse{State: prior}
		bucket.Read(t.Context(), resource.ReadRequest{State: prior}, &response)
		if !response.Diagnostics.HasError() || !response.State.Raw.Equal(prior.Raw) {
			t.Fatalf("managed refresh must reject absent legacy readback and preserve state: %v", response.Diagnostics)
		}
	}
}

func TestBucketLifecycleClearConfirmsCombinedSettings(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"confirmed", "quota-mismatch", "server-rollback", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			var writes atomic.Int32
			bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/GetClusterStatus":
					version := "2.6.0"
					if scenario == "server-rollback" && writes.Load() != 0 {
						version = "2.0.0"
					}
					corsTestJSON(t, w, fmt.Sprintf(`{"nodes":[{"id":"test-node","isUp":true,"garageVersion":%q}]}`, version))
				case "/v2/UpdateBucket":
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if string(body["lifecycleRules"]) != "[]" || body["corsRules"] != nil || body["websiteAccess"] != nil ||
						!strings.Contains(string(body["quotas"]), `"maxObjects":55`) {
						t.Errorf("unexpected bucket update payload: %v", body)
					}
					writes.Add(1)
					panic(http.ErrAbortHandler)
				case "/v2/GetBucketInfo":
					switch scenario {
					case "unavailable":
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
					case "quota-mismatch":
						corsTestJSON(t, w, corsTestResponse())
					default:
						corsTestJSON(t, w, strings.Replace(corsTestResponse(), `"maxObjects":40`, `"maxObjects":55`, 1))
					}
				default:
					t.Errorf("unexpected bucket request: %s", r.URL.Path)
					http.Error(w, "unexpected call", http.StatusBadRequest)
				}
			})
			prior := lifecycleTestPolicy(t, empty, "expire")
			plan := lifecycleTestPolicy(t, empty, "")
			if diags := plan.SetAttribute(t.Context(), path.Root("max_objects"), types.Int64Value(55)); diags.HasError() {
				t.Fatal(diags)
			}
			response := resource.UpdateResponse{State: prior}
			bucket.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan(plan)}, &response)
			if writes.Load() != 1 {
				t.Fatalf("ambiguous response caused %d writes", writes.Load())
			}
			if scenario == "confirmed" {
				var rules types.List
				if diags := response.State.GetAttribute(t.Context(), path.Root("lifecycle_rules"), &rules); diags.HasError() {
					t.Fatal(diags)
				}
				if response.Diagnostics.HasError() || rules.IsNull() || len(rules.Elements()) != 0 {
					t.Fatalf("confirmed clear must retain managed empty state: %v", response.Diagnostics)
				}
			} else if !response.Diagnostics.HasError() || !strings.Contains(fmt.Sprint(response.Diagnostics), corsBucketID) ||
				!response.State.Raw.Equal(prior.Raw) {
				t.Fatalf("unconfirmed update must preserve state and report recovery with the bucket ID: %v", response.Diagnostics)
			}
		})
	}
}
