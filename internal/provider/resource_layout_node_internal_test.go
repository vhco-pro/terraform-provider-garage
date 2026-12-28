package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

// TestBuildRoleChange ensures the request body sent to Garage's
// UpdateClusterLayout endpoint matches the NodeAssignedRole schema in all
// supported shapes. Regression test for
// https://github.com/vhco-pro/terraform-provider-garage/issues/1 — where nil
// tags marshaled to JSON null and Garage rejected the request with 400.
func TestBuildRoleChange(t *testing.T) {
	t.Parallel()

	const nodeID = "0000000000000000000000000000000000000000000000000000000000000001"

	tests := []struct {
		name        string
		zone        string
		capacity    types.Int64
		tags        []string
		remove      bool
		wantSubstrs []string
		notSubstrs  []string
	}{
		{
			name:        "omitted_tags_marshals_as_empty_array",
			zone:        "dc1",
			capacity:    types.Int64Value(1073741824),
			tags:        nil,
			wantSubstrs: []string{`"tags":[]`, `"zone":"dc1"`, `"capacity":1073741824`},
			notSubstrs:  []string{`"tags":null`},
		},
		{
			name:        "explicit_empty_tags_marshals_as_empty_array",
			zone:        "dc1",
			capacity:    types.Int64Value(1073741824),
			tags:        []string{},
			wantSubstrs: []string{`"tags":[]`},
			notSubstrs:  []string{`"tags":null`},
		},
		{
			name:        "populated_tags_preserved",
			zone:        "dc1",
			capacity:    types.Int64Value(1073741824),
			tags:        []string{"storage", "primary"},
			wantSubstrs: []string{`"tags":["storage","primary"]`},
		},
		{
			name:        "null_capacity_omitted_for_gateway",
			zone:        "dc1",
			capacity:    types.Int64Null(),
			tags:        []string{},
			wantSubstrs: []string{`"tags":[]`, `"zone":"dc1"`},
			notSubstrs:  []string{`"capacity"`},
		},
		{
			name:        "remove_shape",
			remove:      true,
			wantSubstrs: []string{`"remove":true`, `"id":"` + nodeID + `"`},
			notSubstrs:  []string{`"tags"`, `"zone"`, `"capacity"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rc, err := buildRoleChange(nodeID, tt.zone, tt.capacity, tt.tags, tt.remove)
			if err != nil {
				t.Fatalf("buildRoleChange returned error: %v", err)
			}
			b, err := json.Marshal(rc)
			if err != nil {
				t.Fatalf("marshal role change: %v", err)
			}
			got := string(b)
			for _, want := range tt.wantSubstrs {
				if !contains(got, want) {
					t.Errorf("payload %s missing %q", got, want)
				}
			}
			for _, bad := range tt.notSubstrs {
				if contains(got, bad) {
					t.Errorf("payload %s must not contain %q", got, bad)
				}
			}
		})
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestLayoutApplyErrorDoesNotExposeResponseBody(t *testing.T) {
	t.Parallel()
	const canary = "diagnostic-test-value"

	for _, test := range []struct {
		name   string
		body   string
		want   string
		status int
	}{
		{name: "unexpected error", body: canary, want: "unexpected HTTP status", status: http.StatusInternalServerError},
		{name: "replication guard", body: "smaller than the replication factor: " + canary, want: "smaller than the replication factor", status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			routes := http.NewServeMux()
			routes.HandleFunc("/v2/GetClusterLayout", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if _, err := w.Write([]byte("{\"version\":7}")); err != nil {
					t.Error(err)
				}
			})
			routes.HandleFunc("/v2/UpdateClusterLayout", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			routes.HandleFunc("/v2/ApplyClusterLayout", func(w http.ResponseWriter, req *http.Request) {
				http.Error(w, test.body, test.status)
			})
			server := httptest.NewServer(routes)
			t.Cleanup(server.Close)

			client, err := garage.NewGarageClient(server.URL, "local-test-token")
			if err != nil {
				t.Fatal(err)
			}
			resource := &LayoutNodeResource{client: client}
			_, err = resource.stageAndApply(t.Context(), strings.Repeat("a", 64), "", types.Int64Null(), nil, true)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), strconv.Itoa(test.status)) {
				t.Fatalf("layout error = %v, want HTTP status %d and %q", err, test.status, test.want)
			}
			if strings.Contains(err.Error(), canary) {
				t.Fatal("layout error contains a value from the response body")
			}
		})
	}
}
