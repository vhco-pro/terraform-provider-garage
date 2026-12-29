package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

const clusterLayoutID = "cluster-layout"

var clusterLayoutRoleType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"zone": types.StringType, "capacity": types.Int64Type, "tags": types.SetType{ElemType: types.StringType},
}}

type clusterLayoutResource struct {
	client *garage.ClientWithResponses
}

type clusterLayoutModel struct {
	ID            types.String `tfsdk:"id"`
	LayoutVersion types.Int64  `tfsdk:"layout_version"`
	Roles         types.Map    `tfsdk:"roles"`
	RemoveNodeIDs types.Set    `tfsdk:"remove_node_ids"`
}

type clusterLayoutRoleModel struct {
	Zone     types.String `tfsdk:"zone"`
	Capacity types.Int64  `tfsdk:"capacity"`
	Tags     types.Set    `tfsdk:"tags"`
}

var (
	_ resource.ResourceWithConfigure      = (*clusterLayoutResource)(nil)
	_ resource.ResourceWithValidateConfig = (*clusterLayoutResource)(nil)
	_ resource.ResourceWithImportState    = (*clusterLayoutResource)(nil)
)

func NewClusterLayoutResource() resource.Resource { return &clusterLayoutResource{} }

func (r *clusterLayoutResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster_layout"
}

func (r *clusterLayoutResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*garage.GarageClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Garage client", fmt.Sprintf("Expected *garage.GarageClient, got %T.", req.ProviderData))
		return
	}
	r.client = client.ClusterLayout()
}

func (r *clusterLayoutResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Applies multiple Garage node-role changes in one layout version. " +
			"Use a direct Admin endpoint for Garage 2.6.0 or a compatible later 2.x version. " +
			"Keep one layout writer per cluster across Terraform states, CI and manual administration. " +
			"The Admin token needs `GetClusterStatus`, `GetClusterLayout`, `UpdateClusterLayout`, " +
			"`PreviewClusterLayoutChanges` and `ApplyClusterLayout` permissions.\n\n" +
			"Connect the storage nodes before applying the example. For replication factor three, " +
			"the initial batch needs three connected storage nodes. Set the cluster's replication factor in Garage.\n\n" +
			"To adopt an existing layout, back up Terraform state and remove any per-node layout resources " +
			"from configuration and state with `terraform state rm` before applying either configuration. " +
			"Keep other layout writers paused during adoption. Import with " +
			"`terraform import garage_cluster_layout.cluster cluster-layout` and inspect the first plan. " +
			"Keep only the roles you intend to manage in the map. Omitting a role or destroying this resource " +
			"relinquishes ownership and leaves the role active in Garage.\n\n" +
			"Use `remove_node_ids` to explicitly remove roles. After applying a change, check Garage's " +
			"cluster status and wait for the former role to finish draining before decommissioning its node or storage.\n\n" +
			"On a staging or apply error, inspect the active version, roles and pending stage on the same Garage node. " +
			"Coordinate with other operators to resolve unexpected changes, then refresh state and review a new plan. " +
			"The provider never automatically reverts or retries staged writes.",
		Attributes: map[string]schema.Attribute{
			"id":             schema.StringAttribute{Computed: true, Description: "The singleton resource ID, cluster-layout."},
			"layout_version": schema.Int64Attribute{Computed: true, Description: "The active Garage layout version."},
			"roles": schema.MapNestedAttribute{
				Optional: true, Description: "Managed roles keyed by full lowercase 64-character hexadecimal Garage node ID. Unlisted roles remain in Garage.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"zone":     schema.StringAttribute{Required: true, Description: "Nonempty Garage zone."},
					"capacity": schema.Int64Attribute{Optional: true, Description: "Storage capacity in bytes, at least 1024. Omit for a gateway role."},
					"tags":     schema.SetAttribute{Optional: true, ElementType: types.StringType, Description: "Unordered Garage node tags."},
				}},
			},
			"remove_node_ids": schema.SetAttribute{
				Optional: true, ElementType: types.StringType,
				Description: "Roles to remove explicitly, identified by full lowercase 64-character hexadecimal node IDs. Do not list the same ID in roles.",
			},
		},
	}
}

func (r *clusterLayoutResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var model clusterLayoutModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, collection := range []attr.Value{model.Roles, model.RemoveNodeIDs} {
		value, err := collection.ToTerraformValue(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Invalid layout configuration", "Verify the role map and removal set.")
			return
		}
		if !value.IsFullyKnown() {
			return
		}
	}
	_, _, diagnostics := decodeClusterLayout(ctx, model)
	resp.Diagnostics.Append(diagnostics...)
}

func (r *clusterLayoutResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan clusterLayoutModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		r.writePlan(ctx, plan, &resp.State, &resp.Diagnostics)
	}
}

func (r *clusterLayoutResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan clusterLayoutModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !resp.Diagnostics.HasError() {
		r.writePlan(ctx, plan, &resp.State, &resp.Diagnostics)
	}
}

func (r *clusterLayoutResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
}

func (r *clusterLayoutResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state clusterLayoutModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	layout, err := r.readLayout(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read cluster layout", err.Error())
		return
	}
	live := activeLayoutRoles(layout)
	if !state.Roles.IsNull() {
		roles := make(map[string]clusterLayoutRoleModel)
		prior := make(map[string]clusterLayoutRoleModel)
		resp.Diagnostics.Append(state.Roles.ElementsAs(ctx, &prior, false)...)
		for id, input := range prior {
			if actual, ok := live[id]; ok {
				roles[id] = refreshedRole(ctx, actual, input.Tags.IsNull(), &resp.Diagnostics)
			}
		}
		next, ds := types.MapValueFrom(ctx, clusterLayoutRoleType, roles)
		resp.Diagnostics.Append(ds...)
		state.Roles = next
	}
	if !state.RemoveNodeIDs.IsNull() {
		var removals []string
		resp.Diagnostics.Append(state.RemoveNodeIDs.ElementsAs(ctx, &removals, false)...)
		absent := slices.DeleteFunc(removals, func(id string) bool { _, exists := live[id]; return exists })
		next, ds := types.SetValueFrom(ctx, types.StringType, absent)
		resp.Diagnostics.Append(ds...)
		state.RemoveNodeIDs = next
	}
	state.LayoutVersion = types.Int64Value(layout.Version)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *clusterLayoutResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID != clusterLayoutID {
		resp.Diagnostics.AddError("Invalid layout import ID", "Import the singleton cluster layout with ID cluster-layout.")
		return
	}
	layout, err := r.readLayout(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot import cluster layout", err.Error())
		return
	}
	roles := make(map[string]clusterLayoutRoleModel, len(layout.Roles))
	for _, role := range layout.Roles {
		roles[role.Id] = refreshedRole(ctx, role, true, &resp.Diagnostics)
	}
	roleMap, ds := types.MapValueFrom(ctx, clusterLayoutRoleType, roles)
	resp.Diagnostics.Append(ds...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, clusterLayoutModel{
			ID: types.StringValue(clusterLayoutID), LayoutVersion: types.Int64Value(layout.Version),
			Roles: roleMap, RemoveNodeIDs: types.SetNull(types.StringType),
		})...)
	}
}

func refreshedRole(ctx context.Context, live garage.LayoutNodeRole, preferNullTags bool, diagnostics *diag.Diagnostics) clusterLayoutRoleModel {
	tags := types.SetNull(types.StringType)
	if len(live.Tags) > 0 || !preferNullTags {
		value, ds := types.SetValueFrom(ctx, types.StringType, append([]string{}, live.Tags...))
		diagnostics.Append(ds...)
		tags = value
	}
	return clusterLayoutRoleModel{Zone: types.StringValue(live.Zone), Capacity: types.Int64PointerValue(live.Capacity), Tags: tags}
}

func decodeClusterLayout(ctx context.Context, model clusterLayoutModel) (map[string]garage.LayoutNodeRole, []string, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	var roles map[string]clusterLayoutRoleModel
	var removals []string
	diagnostics.Append(model.Roles.ElementsAs(ctx, &roles, false)...)
	diagnostics.Append(model.RemoveNodeIDs.ElementsAs(ctx, &removals, false)...)
	desired := make(map[string]garage.LayoutNodeRole, len(roles))
	if diagnostics.HasError() {
		return desired, removals, diagnostics
	}
	if len(roles)+len(removals) == 0 {
		diagnostics.AddError("Empty cluster layout configuration", "Set roles or remove_node_ids to manage at least one node.")
	}
	for id, role := range roles {
		if !regexpNodeID.MatchString(id) || strings.TrimSpace(role.Zone.ValueString()) == "" {
			diagnostics.AddError("Invalid layout role", "Each role needs a lowercase 64-character hexadecimal node ID and a nonempty zone.")
		}
		if !role.Capacity.IsNull() && role.Capacity.ValueInt64() < 1024 {
			diagnostics.AddError("Invalid storage capacity", "Set capacity to at least 1024 bytes, or omit it for a gateway.")
		}
		var tags []string
		diagnostics.Append(role.Tags.ElementsAs(ctx, &tags, false)...)
		slices.Sort(tags)
		desired[id] = garage.LayoutNodeRole{
			Id: id, Zone: role.Zone.ValueString(), Capacity: role.Capacity.ValueInt64Pointer(), Tags: tags,
		}
	}
	for _, id := range removals {
		if !regexpNodeID.MatchString(id) {
			diagnostics.AddError("Invalid removal target", "Each removal target needs a lowercase 64-character hexadecimal node ID.")
		}
		if _, exists := desired[id]; exists {
			diagnostics.AddError("Conflicting layout role", "Specify a node in roles or remove_node_ids.")
		}
	}
	return desired, removals, diagnostics
}

func (r *clusterLayoutResource) writePlan(ctx context.Context, plan clusterLayoutModel, state *tfsdk.State, diagnostics *diag.Diagnostics) {
	roles, removals, ds := decodeClusterLayout(ctx, plan)
	diagnostics.Append(ds...)
	if diagnostics.HasError() {
		return
	}
	layout, err := r.readLayout(ctx)
	if err != nil {
		diagnostics.AddError("Cannot read cluster layout", err.Error())
		return
	}
	version, err := r.applyLayout(ctx, layout, roles, removals)
	if err != nil {
		diagnostics.AddError("Cannot apply cluster layout", err.Error())
		return
	}
	plan.ID = types.StringValue(clusterLayoutID)
	plan.LayoutVersion = types.Int64Value(version)
	diagnostics.Append(state.Set(ctx, &plan)...)
}

func (r *clusterLayoutResource) readLayout(ctx context.Context) (*garage.GetClusterLayoutResponse, error) {
	resp, err := r.client.GetClusterLayoutWithResponse(ctx)
	if err != nil {
		return nil, errors.New("GetClusterLayout did not return a readable response")
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("GetClusterLayout returned HTTP %d", resp.StatusCode())
	}
	return resp.JSON200, nil
}

func (r *clusterLayoutResource) applyLayout(ctx context.Context, before *garage.GetClusterLayoutResponse, roles map[string]garage.LayoutNodeRole, removals []string) (int64, error) {
	expected := activeLayoutRoles(before)
	changed := make(map[string]garage.LayoutNodeRole)
	newStorage := make(map[string]struct{})
	for id, role := range roles {
		old, exists := expected[id]
		if exists && sameLayoutRole(old, role) {
			continue
		}
		changed[id] = role
		expected[id] = role
		if role.Capacity != nil && (!exists || old.Capacity == nil) {
			newStorage[id] = struct{}{}
		}
	}
	for _, id := range removals {
		if _, exists := expected[id]; exists {
			changed[id] = garage.LayoutNodeRole{}
			delete(expected, id)
		}
	}
	if len(changed) == 0 {
		return before.Version, nil
	}
	if before.StagedParameters != nil || len(before.StagedRoleChanges) != 0 {
		return 0, errors.New("existing Garage layout changes are staged. Inspect and resolve that stage before retrying")
	}
	if err := r.checkLayoutTargets(ctx, newStorage); err != nil {
		return 0, err
	}
	changes := make([]garage.NodeRoleChangeRequest, 0, len(changed))
	for _, id := range slices.Sorted(maps.Keys(changed)) {
		role := changed[id]
		change, err := buildRoleChange(id, role.Zone, types.Int64PointerValue(role.Capacity), role.Tags, role.Id == "")
		if err != nil {
			return 0, errors.New("could not encode the Garage layout roles")
		}
		changes = append(changes, change)
	}
	stage, err := r.client.UpdateClusterLayoutWithResponse(ctx, garage.UpdateClusterLayoutRequest{Roles: &changes})
	if err != nil || stage.JSON200 == nil {
		return 0, errors.New("staging the requested layout could not be confirmed. Inspect Garage's pending stage before retrying")
	}
	if !matchesLayoutStage(stage.JSON200, before, changed) {
		return 0, errors.New("the staged layout differs from the requested changes. Inspect Garage's pending stage before retrying")
	}
	preview, err := r.client.PreviewClusterLayoutChangesWithResponse(ctx)
	if err != nil || preview.JSON200 == nil {
		return 0, errors.New("the staged layout preview could not be read from Garage. Inspect Garage's pending stage before retrying")
	}
	raw, err := preview.JSON200.MarshalJSON()
	var result struct {
		Layout *garage.GetClusterLayoutResponse `json:"newLayout"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Layout == nil ||
		!maps.EqualFunc(activeLayoutRoles(result.Layout), expected, sameLayoutRole) ||
		!reflect.DeepEqual(result.Layout.Parameters, before.Parameters) {
		return 0, errors.New("the Garage layout preview did not match the request. Inspect Garage's pending stage before retrying")
	}
	if err := r.checkLayoutTargets(ctx, newStorage); err != nil {
		return 0, fmt.Errorf("%w. Inspect Garage's pending stage before retrying", err)
	}
	current, err := r.readLayout(ctx)
	if err != nil || !matchesLayoutStage(current, before, changed) {
		return 0, errors.New("the staged layout or active version changed before apply. Inspect Garage's pending stage before retrying")
	}

	version := before.Version + 1
	// The active layout is authoritative even when the apply response is lost.
	_, _ = r.client.ApplyClusterLayoutWithResponse(ctx, garage.ApplyClusterLayoutRequest{Version: version})
	committed, err := r.readLayout(ctx)
	if err == nil && committed.Version == version && reflect.DeepEqual(committed.Parameters, before.Parameters) &&
		maps.EqualFunc(activeLayoutRoles(committed), expected, sameLayoutRole) {
		return version, nil
	}
	if committed != nil {
		return 0, fmt.Errorf("layout version %d could not be confirmed from Garage's active version %d. Inspect the active layout and pending stage before retrying", version, committed.Version)
	}
	return 0, fmt.Errorf("layout version %d could not be confirmed. Inspect the active layout and pending stage before retrying", version)
}

func (r *clusterLayoutResource) checkLayoutTargets(ctx context.Context, newStorage map[string]struct{}) error {
	resp, err := r.client.GetClusterStatusWithResponse(ctx)
	if err != nil || resp.JSON200 == nil {
		return errors.New("GetClusterStatus could not be read. Verify the endpoint and the Admin token's cluster status permission")
	}
	connected := make(map[string]bool)
	for _, node := range resp.JSON200.Nodes {
		if !node.IsUp {
			continue
		}
		version := bucketPolicyGarageVersion.FindStringSubmatch(derefLayoutVersion(node.GarageVersion))
		if len(version) != 2 {
			return errors.New("all connected nodes must report Garage 2.6.0 or a compatible later 2.x version")
		}
		minor, err := strconv.Atoi(version[1])
		if err != nil || minor < 6 {
			return errors.New("all connected nodes must report Garage 2.6.0 or a compatible later 2.x version")
		}
		connected[node.Id] = true
	}
	if len(connected) == 0 {
		return errors.New("GetClusterStatus did not report a connected node")
	}
	for _, id := range slices.Sorted(maps.Keys(newStorage)) {
		if !connected[id] {
			return fmt.Errorf("storage target %s is not connected to the selected Garage node", id)
		}
	}
	return nil
}

func derefLayoutVersion(version *string) string {
	if version == nil {
		return ""
	}
	return *version
}

func activeLayoutRoles(layout *garage.GetClusterLayoutResponse) map[string]garage.LayoutNodeRole {
	roles := make(map[string]garage.LayoutNodeRole, len(layout.Roles))
	for _, role := range layout.Roles {
		roles[role.Id] = role
	}
	return roles
}

func sameLayoutRole(a, b garage.LayoutNodeRole) bool {
	return a.Zone == b.Zone && sameBucketSetting(a.Capacity, b.Capacity) &&
		slices.Equal(slices.Sorted(slices.Values(a.Tags)), slices.Sorted(slices.Values(b.Tags)))
}

func matchesLayoutStage(current, before *garage.GetClusterLayoutResponse, changes map[string]garage.LayoutNodeRole) bool {
	if current.Version != before.Version || current.StagedParameters != nil ||
		!reflect.DeepEqual(current.Parameters, before.Parameters) ||
		!maps.EqualFunc(activeLayoutRoles(current), activeLayoutRoles(before), sameLayoutRole) ||
		len(current.StagedRoleChanges) != len(changes) {
		return false
	}
	remaining := maps.Clone(changes)
	for _, change := range current.StagedRoleChanges {
		want, exists := remaining[change.Id]
		if !exists {
			return false
		}
		delete(remaining, change.Id)
		remove, err := change.AsNodeRoleChange0()
		if err != nil || remove.Remove != (want.Id == "") {
			return false
		}
		if !remove.Remove {
			actual, err := change.AsNodeAssignedRole()
			if err != nil || !sameLayoutRole(garage.LayoutNodeRole{
				Zone: actual.Zone, Capacity: actual.Capacity, Tags: actual.Tags,
			}, want) {
				return false
			}
		}
	}
	return len(remaining) == 0
}
