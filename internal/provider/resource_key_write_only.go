package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

var (
	_ resource.Resource              = &WriteOnlyKeyResource{}
	_ resource.ResourceWithConfigure = &WriteOnlyKeyResource{}

	predefinedKeyID     = regexp.MustCompile(`^[A-Za-z0-9._-]{8,}$`)
	predefinedKeySecret = regexp.MustCompile(`^[!-~]{16,}$`)
)

type WriteOnlyKeyResource struct {
	client *garage.ClientWithResponses
}

type writeOnlyKeyModel struct {
	AccessKeyID     types.String `tfsdk:"access_key_id_wo"`
	SecretAccessKey types.String `tfsdk:"secret_access_key_wo"`
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
}

func NewWriteOnlyKeyResource() resource.Resource {
	return &WriteOnlyKeyResource{}
}

func (r *WriteOnlyKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*garage.GarageClient)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider configuration", "The write-only key resource requires a Garage API client.")
		return
	}
	r.client = client.WriteOnlyKeys()
}

func (r *WriteOnlyKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_key_write_only"
}

func (r *WriteOnlyKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `Provisions a predefined Garage access key with write-only inputs.
Use Terraform 1.11 or OpenTofu 1.11 or later. Remote endpoints require HTTPS, and the provider refuses redirects.

The resource stores the returned key ID for bucket grants. Assign one provisioner per key ID on the cluster.
Destroying the resource retires the ID. To rotate or recover, provision a new pair and move its grants before
removing a working key. Provision new pairs through normal apply. The Terraform import command is unsupported.`,
		Attributes: map[string]schema.Attribute{
			"access_key_id_wo": schema.StringAttribute{
				Description: "Predefined access key ID. Used at creation. Garage returns the ID as the durable id attribute.",
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
			},
			"secret_access_key_wo": schema.StringAttribute{
				Description: "Predefined access key secret. Used at creation. Changing this input does not rotate the key.",
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
			},
			"id": schema.StringAttribute{
				Description:   "Garage access key identifier. Use it when granting bucket permissions.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description:   "Friendly name. If omitted on creation, Garage selects the name.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *WriteOnlyKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config writeOnlyKeyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	input := garage.ImportKeyRequest{
		AccessKeyId:     config.AccessKeyID.ValueString(),
		SecretAccessKey: config.SecretAccessKey.ValueString(),
		Name:            config.Name.ValueStringPointer(),
	}
	if !predefinedKeyID.MatchString(input.AccessKeyId) || !predefinedKeySecret.MatchString(input.SecretAccessKey) {
		resp.Diagnostics.AddError("Invalid predefined key pair", "Use an access key ID with at least eight ASCII letters, digits, dots, underscores or hyphens, and a secret with at least sixteen printable ASCII characters without spaces.")
		return
	}
	result, err := r.client.ImportKeyWithResponse(ctx, input)
	if err != nil {
		resp.Diagnostics.AddError("Could not confirm key creation", "Verify the Garage endpoint and inspect the key ID in Garage before retrying. Remote endpoints require HTTPS and redirects are refused.")
		return
	}
	if result.StatusCode() == http.StatusConflict {
		resp.Diagnostics.AddError("Key ID is already in use or retired", "Use a fresh key pair. Garage does not replace existing keys or reuse retired IDs.")
		return
	}
	if result.JSON200 == nil || result.JSON200.AccessKeyId != input.AccessKeyId {
		resp.Diagnostics.AddError("Could not confirm key creation", fmt.Sprintf("Garage returned HTTP %d without the expected key. Inspect the key ID in Garage before retrying.", result.StatusCode()))
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, writeOnlyKeyState(result.JSON200))...)
}

func (r *WriteOnlyKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state writeOnlyKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.readKey(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Could not read the write-only key", err.Error())
		return
	}
	if key == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, writeOnlyKeyState(key))...)
}

func (r *WriteOnlyKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior, plan writeOnlyKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := prior.ID.ValueString()
	if plan.Name.ValueStringPointer() != nil {
		result, err := r.client.UpdateKeyWithResponse(ctx, &garage.UpdateKeyParams{Id: id},
			garage.UpdateKeyRequestBody{Name: plan.Name.ValueStringPointer()})
		if err != nil {
			resp.Diagnostics.AddError("Could not update the write-only key", "Verify that Garage is reachable and inspect the key before retrying.")
			return
		}
		if result.StatusCode() != http.StatusOK {
			resp.Diagnostics.AddError("Could not update the write-only key", fmt.Sprintf("Garage returned HTTP %d.", result.StatusCode()))
			return
		}
	}
	key, err := r.readKey(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the updated write-only key", err.Error())
		return
	}
	if key == nil {
		resp.Diagnostics.AddError("Could not read the updated write-only key", "Garage no longer has the key. Refresh the state and provision a fresh pair.")
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, writeOnlyKeyState(key))...)
}

func (r *WriteOnlyKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state writeOnlyKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.client.DeleteKeyWithResponse(ctx, &garage.DeleteKeyParams{Id: state.ID.ValueString()})
	if err != nil {
		resp.Diagnostics.AddError("Could not delete the write-only key", "Verify that Garage is reachable and inspect the key before retrying.")
		return
	}
	switch result.StatusCode() {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return
	default:
		resp.Diagnostics.AddError("Could not delete the write-only key", fmt.Sprintf("Garage returned HTTP %d.", result.StatusCode()))
	}
}

func (r *WriteOnlyKeyResource) readKey(ctx context.Context, id string) (*garage.GetKeyInfoResponse, error) {
	result, err := r.client.GetKeyInfoWithResponse(ctx, &garage.GetKeyInfoParams{Id: &id})
	if err != nil {
		return nil, errors.New("verify that the Garage endpoint is reachable")
	}
	if result.StatusCode() == http.StatusNotFound {
		return nil, nil
	}
	if result.JSON200 == nil || result.JSON200.AccessKeyId != id {
		return nil, fmt.Errorf("received HTTP %d without the expected Garage key", result.StatusCode())
	}
	return result.JSON200, nil
}

func writeOnlyKeyState(key *garage.GetKeyInfoResponse) writeOnlyKeyModel {
	return writeOnlyKeyModel{ID: types.StringValue(key.AccessKeyId), Name: types.StringValue(key.Name)}
}
