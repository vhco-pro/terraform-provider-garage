package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

const corsBucketID = "0000000000000000000000000000000000000000000000000000000000000034"

func corsTestBucket(t *testing.T, handler http.HandlerFunc) (*BucketResource, tfsdk.State) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := garage.NewGarageClient(server.URL, "synthetic-token")
	if err != nil {
		t.Fatal(err)
	}
	bucket := &BucketResource{client: client}
	var response resource.SchemaResponse
	bucket.Schema(t.Context(), resource.SchemaRequest{}, &response)
	state := tfsdk.State{Schema: response.Schema}
	return bucket, state
}

func corsTestState(t *testing.T, state tfsdk.State, managed bool) tfsdk.State {
	t.Helper()
	diags := state.Set(t.Context(), BucketResourceModel{
		ID:             types.StringValue(corsBucketID),
		GlobalAlias:    types.StringValue("cors-example"),
		WebsiteAccess:  types.BoolValue(true),
		IndexDocument:  types.StringValue("index.html"),
		MaxObjects:     types.Int64Value(40),
		CorsRules:      types.ListNull(bucketCORSRuleType),
		LifecycleRules: types.ListNull(bucketLifecycleRuleType),
	})
	if diags.HasError() {
		t.Fatalf("seed bucket: %v", diags)
	}
	if managed {
		cors, ok := state.Schema.(schema.Schema).Attributes["cors_rules"].(schema.ListNestedAttribute)
		if !ok {
			t.Fatal("garage_bucket needs an optional ordered cors_rules attribute")
		}
		list := types.ListValueMust(cors.NestedObject.Type(), nil)
		if diags := state.SetAttribute(t.Context(), path.Root("cors_rules"), list); diags.HasError() {
			t.Fatalf("seed CORS rules: %v", diags)
		}
	}
	return state
}

func corsTestJSON(t *testing.T, w http.ResponseWriter, jsonBody string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if _, err := fmt.Fprint(w, jsonBody); err != nil {
		t.Error(err)
	}
}

func corsTestResponse() string {
	return fmt.Sprintf(`{"id":%q,"globalAliases":["cors-example"],"websiteAccess":true,"websiteConfig":{"indexDocument":"index.html"},"quotas":{"maxObjects":40}}`, corsBucketID)
}

func TestBucketCORSChecksCapabilityBeforeCreating(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name      string
		version   string
		status    int
		wantError string
	}{
		{name: "old version", version: "v2.0.0", wantError: "2.6.0"},
		{name: "unknown version", version: "unknown", wantError: "version"},
		{name: "permission denied", status: http.StatusForbidden, wantError: "GetClusterStatus"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v2/GetClusterStatus" {
					t.Errorf("CORS capability failure allowed a bucket request: %s", r.URL.Path)
					http.Error(w, "unexpected call", http.StatusBadRequest)
					return
				}
				if scenario.status != 0 {
					http.Error(w, "permission denied", scenario.status)
					return
				}
				corsTestJSON(t, w, fmt.Sprintf(`{"nodes":[{"id":"test-node","isUp":true,"garageVersion":%q}]}`, scenario.version))
			})
			plan := corsTestState(t, empty, true)
			response := resource.CreateResponse{State: empty}
			bucket.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(plan)}, &response)
			if !response.Diagnostics.HasError() || !strings.Contains(fmt.Sprint(response.Diagnostics), scenario.wantError) {
				t.Fatalf("create needs a capability diagnostic containing %q, got %v", scenario.wantError, response.Diagnostics)
			}
		})
	}
}

func TestBucketCORSOnlyUpdateAndLostResponse(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name       string
		dropUpdate bool
		wantQuotas bool
	}{
		{name: "clear"},
		{name: "clear after an ambiguous response", dropUpdate: true},
		{name: "clear with a quota change", wantQuotas: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var applied atomic.Bool
			bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/GetClusterStatus":
					corsTestJSON(t, w, `{"nodes":[{"id":"test-node","isUp":true,"garageVersion":"v2.6.0"}]}`)
				case "/v2/UpdateBucket":
					var body map[string]json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if string(body["corsRules"]) != "[]" || body["websiteAccess"] != nil || (body["quotas"] != nil) != scenario.wantQuotas {
						t.Errorf("unexpected bucket update payload: %v", body)
					}
					applied.Store(true)
					if scenario.dropUpdate {
						panic(http.ErrAbortHandler)
					}
					if scenario.wantQuotas {
						corsTestJSON(t, w, strings.Replace(corsTestResponse(), `"maxObjects":40`, `"maxObjects":55`, 1))
						return
					}
					corsTestJSON(t, w, corsTestResponse())
				case "/v2/GetBucketInfo":
					if !applied.Load() {
						corsTestJSON(t, w, strings.TrimSuffix(corsTestResponse(), "}")+`,"corsRules":[{"AllowedOrigin":["https://fixture.example"],"AllowedMethod":["GET"]}]}`)
						return
					}
					if !scenario.dropUpdate {
						t.Error("unexpected reconciliation read")
					}
					corsTestJSON(t, w, corsTestResponse())
				default:
					t.Errorf("unexpected bucket request: %s", r.URL.Path)
					http.Error(w, "unexpected call", http.StatusBadRequest)
				}
			})
			prior := corsTestState(t, empty, false)
			plan := corsTestState(t, empty, true)
			if scenario.wantQuotas {
				if diags := plan.SetAttribute(t.Context(), path.Root("max_objects"), types.Int64Value(55)); diags.HasError() {
					t.Fatal(diags)
				}
			}
			response := resource.UpdateResponse{State: prior}
			bucket.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan(plan)}, &response)
			if response.Diagnostics.HasError() {
				t.Fatalf("clear CORS: %v", response.Diagnostics)
			}
			var rules types.List
			if diags := response.State.GetAttribute(t.Context(), path.Root("cors_rules"), &rules); diags.HasError() {
				t.Fatal(diags)
			}
			if rules.IsNull() || len(rules.Elements()) != 0 {
				t.Fatalf("CORS ownership must still be a known empty policy, got %s", rules.String())
			}
		})
	}
}

func TestBucketCORSOmittedUsesLegacyUpdatePath(t *testing.T) {
	t.Parallel()
	bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/UpdateBucket" {
			t.Errorf("an unmanaged policy must not check cluster versions: %s", r.URL.Path)
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["corsRules"] != nil || body["quotas"] == nil || body["websiteAccess"] == nil {
			t.Errorf("unexpected legacy payload: %v", body)
		}
		corsTestJSON(t, w, corsTestResponse())
	})
	prior := corsTestState(t, empty, false)
	response := resource.UpdateResponse{State: prior}
	bucket.Update(t.Context(), resource.UpdateRequest{State: prior, Plan: tfsdk.Plan(prior)}, &response)
	if response.Diagnostics.HasError() {
		t.Fatalf("legacy update: %v", response.Diagnostics)
	}
}

func TestBucketCORSCreateReconcilesLostResponse(t *testing.T) {
	t.Parallel()
	for _, observation := range []string{"confirmed", "mismatched", "unavailable"} {
		t.Run(observation, func(t *testing.T) {
			matching := observation == "confirmed"
			var writes atomic.Int32
			bucket, empty := corsTestBucket(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/GetClusterStatus":
					corsTestJSON(t, w, `{"nodes":[{"id":"test-node","isUp":true,"garageVersion":"v2.6.0"}]}`)
				case "/v2/CreateBucket":
					corsTestJSON(t, w, corsTestResponse())
				case "/v2/UpdateBucket":
					writes.Add(1)
					panic(http.ErrAbortHandler)
				case "/v2/GetBucketInfo":
					if observation == "unavailable" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					if matching {
						corsTestJSON(t, w, corsTestResponse())
						return
					}
					corsTestJSON(t, w, strings.TrimSuffix(corsTestResponse(), "}")+`,"corsRules":[{"AllowedOrigin":["https://fixture.example"],"AllowedMethod":["GET"]}]}`)
				default:
					t.Errorf("unexpected bucket request: %s", r.URL.Path)
					http.Error(w, "unexpected call", http.StatusBadRequest)
				}
			})
			plan := corsTestState(t, empty, true)
			response := resource.CreateResponse{State: empty}
			bucket.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(plan)}, &response)
			if writes.Load() != 1 {
				t.Fatal("an ambiguous CORS write must be attempted once")
			}
			var state BucketResourceModel
			if diags := response.State.Get(t.Context(), &state); diags.HasError() || state.ID.ValueString() != corsBucketID {
				t.Fatal("create did not retain the confirmed bucket identity")
			}
			if matching {
				if response.Diagnostics.HasError() || state.CorsRules.IsNull() || len(state.CorsRules.Elements()) != 0 {
					t.Fatalf("confirmed CORS update must be usable as managed empty state: %v", response.Diagnostics)
				}
			} else if !response.Diagnostics.HasError() || !state.CorsRules.IsNull() ||
				!strings.Contains(fmt.Sprint(response.Diagnostics), corsBucketID) {
				t.Fatal("unconfirmed CORS update must report recovery with the bucket ID and avoid claiming policy ownership")
			}
		})
	}
}
