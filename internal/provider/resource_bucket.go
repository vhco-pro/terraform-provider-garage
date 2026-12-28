package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

var (
	_ resource.Resource                   = &BucketResource{}
	_ resource.ResourceWithImportState    = &BucketResource{}
	_ resource.ResourceWithConfigure      = &BucketResource{}
	_ resource.ResourceWithValidateConfig = &BucketResource{}
)

type BucketResource struct {
	client *garage.GarageClient
}

type BucketResourceModel struct {
	ID                             types.String `tfsdk:"id"`
	GlobalAlias                    types.String `tfsdk:"global_alias"`
	Created                        types.String `tfsdk:"created"`
	WebsiteAccess                  types.Bool   `tfsdk:"website_access"`
	IndexDocument                  types.String `tfsdk:"index_document"`
	ErrorDocument                  types.String `tfsdk:"error_document"`
	MaxSize                        types.Int64  `tfsdk:"max_size"`
	MaxObjects                     types.Int64  `tfsdk:"max_objects"`
	CorsRules                      types.List   `tfsdk:"cors_rules"`
	LifecycleRules                 types.List   `tfsdk:"lifecycle_rules"`
	Objects                        types.Int64  `tfsdk:"objects"`
	Bytes                          types.Int64  `tfsdk:"bytes"`
	UnfinishedUploads              types.Int64  `tfsdk:"unfinished_uploads"`
	UnfinishedMultipartUploads     types.Int64  `tfsdk:"unfinished_multipart_uploads"`
	UnfinishedMultipartUploadParts types.Int64  `tfsdk:"unfinished_multipart_upload_parts"`
	UnfinishedMultipartUploadBytes types.Int64  `tfsdk:"unfinished_multipart_upload_bytes"`
}

func NewBucketResource() resource.Resource {
	return &BucketResource{}
}

func (r *BucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*garage.GarageClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *garage.GarageClient, got: %T", req.ProviderData),
		)
		return
	}
	r.client = client
}

func (r *BucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket"
}

func (r *BucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Garage S3 bucket.\n\n" +
			"Garage evaluates browser CORS preflights against the global bucket alias. Garage 2.6.0 does not apply the global policy when the request uses a key-local alias.\n\n" +
			"Garage scans lifecycle rules daily using UTC by default or the host time zone when configured. Retention can affect existing matching objects. Start with a dedicated prefix and a day-based retention period. Clearing, disabling or replacing a rule changes the stored policy. An active scan can still use the previous policy, and queued expirations or aborts can still take effect. Expired objects and aborted uploads cannot be recovered by restoring the policy.\n\n" +
			"If a CORS or lifecycle update cannot be confirmed after creating a bucket, use the bucket ID in the diagnostic to inspect its live settings. If Terraform did not keep that ID in state, import the existing bucket before applying again. If Terraform kept the ID but proposes a replacement, verify that the bucket is healthy before removing its tainted status. Re-run the plan and inspect the proposed changes.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Bucket identifier.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"global_alias": schema.StringAttribute{
				Description: "Global alias for the bucket. Must be a valid S3 bucket name.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(regexpBucketAlias, "must be a valid S3 bucket name (lowercase, numbers, hyphens, dots)"),
				},
			},
			"created": schema.StringAttribute{
				Description: "Bucket creation timestamp.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"website_access": schema.BoolAttribute{
				Description: "Whether website access is enabled.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"index_document": schema.StringAttribute{
				Description: "Index document for website access.",
				Optional:    true,
			},
			"error_document": schema.StringAttribute{
				Description: "Error document for website access.",
				Optional:    true,
			},
			"max_size": schema.Int64Attribute{
				Description: "Maximum total size of objects in the bucket (bytes). Null means unlimited.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"max_objects": schema.Int64Attribute{
				Description: "Maximum number of objects in the bucket. Null means unlimited.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseStateForUnknown(),
				},
			},
			"cors_rules":      bucketCORSSchema(),
			"lifecycle_rules": bucketLifecycleSchema(),
			"objects": schema.Int64Attribute{
				Description: "Number of objects in the bucket.",
				Computed:    true,
			},
			"bytes": schema.Int64Attribute{
				Description: "Total size of objects in the bucket (bytes).",
				Computed:    true,
			},
			"unfinished_uploads": schema.Int64Attribute{
				Description: "Number of unfinished uploads.",
				Computed:    true,
			},
			"unfinished_multipart_uploads": schema.Int64Attribute{
				Description: "Number of unfinished multipart uploads.",
				Computed:    true,
			},
			"unfinished_multipart_upload_parts": schema.Int64Attribute{
				Description: "Number of parts in unfinished multipart uploads.",
				Computed:    true,
			},
			"unfinished_multipart_upload_bytes": schema.Int64Attribute{
				Description: "Total bytes in unfinished multipart uploads.",
				Computed:    true,
			},
		},
	}
}

func (r *BucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan BucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	corsRules, corsDiags := bucketCORSRequest(ctx, plan.CorsRules)
	lifecycleRules, lifecycleDiags := bucketLifecycleRequest(ctx, plan.LifecycleRules)
	resp.Diagnostics.Append(corsDiags...)
	resp.Diagnostics.Append(lifecycleDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if corsRules != nil || lifecycleRules != nil {
		policy := bucketPolicyName(lifecycleRules != nil)
		if err := r.checkBucketPolicySupport(ctx, policy); err != nil {
			resp.Diagnostics.AddError("Cannot manage bucket "+policy, err.Error())
			return
		}
	}

	alias := plan.GlobalAlias.ValueString()
	createResp, err := r.client.Inner().CreateBucketWithResponse(ctx, garage.CreateBucketJSONRequestBody{
		GlobalAlias: &alias,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating bucket", err.Error())
		return
	}
	if createResp.JSON200 == nil {
		resp.Diagnostics.AddError("Error creating bucket",
			fmt.Sprintf("unexpected status: %s, body: %s", createResp.Status(), string(createResp.Body)))
		return
	}

	bucket := createResp.JSON200
	plan.ID = types.StringValue(bucket.Id)
	plan.Created = types.StringValue(bucket.Created.Format("2006-01-02T15:04:05Z"))

	// Record the confirmed bucket identity before applying its settings.
	recovery := plan
	if corsRules != nil || lifecycleRules != nil {
		r.mapBucketToState(bucket, &recovery)
		recovery.CorsRules = types.ListNull(bucketCORSRuleType)
		recovery.LifecycleRules = types.ListNull(bucketLifecycleRuleType)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &recovery)...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateBody := garage.UpdateBucketRequestBody{CorsRules: corsRules, LifecycleRules: lifecycleRules}

	if !plan.WebsiteAccess.IsNull() && !plan.WebsiteAccess.IsUnknown() && plan.WebsiteAccess.ValueBool() {
		websiteAccess := garage.UpdateBucketWebsiteAccess{
			Enabled: true,
		}
		if !plan.IndexDocument.IsNull() {
			idx := plan.IndexDocument.ValueString()
			websiteAccess.IndexDocument = &idx
		}
		if !plan.ErrorDocument.IsNull() {
			errDoc := plan.ErrorDocument.ValueString()
			websiteAccess.ErrorDocument = &errDoc
		}
		updateBody.WebsiteAccess = &websiteAccess
	}

	if (!plan.MaxSize.IsNull() && !plan.MaxSize.IsUnknown()) || (!plan.MaxObjects.IsNull() && !plan.MaxObjects.IsUnknown()) {
		quotas := garage.ApiBucketQuotas{}
		if !plan.MaxSize.IsNull() && !plan.MaxSize.IsUnknown() {
			v := plan.MaxSize.ValueInt64()
			quotas.MaxSize = &v
		}
		if !plan.MaxObjects.IsNull() && !plan.MaxObjects.IsUnknown() {
			v := plan.MaxObjects.ValueInt64()
			quotas.MaxObjects = &v
		}
		updateBody.Quotas = &quotas
	}

	if corsRules != nil || lifecycleRules != nil {
		var err error
		bucket, err = r.updateBucketPolicies(ctx, bucket.Id, updateBody, plan)
		if err != nil {
			resp.Diagnostics.AddError("Error applying the new bucket policy", err.Error())
			return
		}
	} else if updateBody.WebsiteAccess != nil || updateBody.Quotas != nil {
		updateResp, err := r.client.Inner().UpdateBucketWithResponse(ctx,
			&garage.UpdateBucketParams{Id: bucket.Id}, updateBody)
		if err != nil {
			resp.Diagnostics.AddError("Error updating bucket after creation", err.Error())
			return
		}
		if updateResp.JSON200 == nil {
			resp.Diagnostics.AddError("Error updating bucket after creation",
				fmt.Sprintf("unexpected status: %s", updateResp.Status()))
			return
		}
		bucket = updateResp.JSON200
	}

	r.mapBucketToState(bucket, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state BucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	getResp, err := r.client.Inner().GetBucketInfoWithResponse(ctx, &garage.GetBucketInfoParams{
		Id: &id,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error reading bucket", err.Error())
		return
	}

	if getResp.HTTPResponse.StatusCode == 404 {
		resp.State.RemoveResource(ctx)
		return
	}

	if getResp.JSON200 == nil {
		resp.Diagnostics.AddError("Error reading bucket",
			fmt.Sprintf("unexpected status: %s", getResp.Status()))
		return
	}

	r.mapBucketToState(getResp.JSON200, &state)
	if !state.CorsRules.IsNull() {
		rules, diags := bucketCORSState(ctx, getResp.JSON200.CorsRules, state.CorsRules)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.CorsRules = rules
	}
	if !state.LifecycleRules.IsNull() {
		if getResp.JSON200.LifecycleRules == nil {
			if err := r.checkBucketPolicySupport(ctx, "lifecycle"); err != nil {
				resp.Diagnostics.AddError("Cannot read bucket lifecycle policy", err.Error())
				return
			}
		}
		rules, diags := bucketLifecycleState(ctx, getResp.JSON200.LifecycleRules, state.LifecycleRules)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.LifecycleRules = rules
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *BucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan BucketResourceModel
	var state BucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	legacy := plan.CorsRules.IsNull() && state.CorsRules.IsNull() &&
		plan.LifecycleRules.IsNull() && state.LifecycleRules.IsNull()
	updateBody := garage.UpdateBucketRequestBody{}
	if legacy || !plan.WebsiteAccess.Equal(state.WebsiteAccess) ||
		!plan.IndexDocument.Equal(state.IndexDocument) || !plan.ErrorDocument.Equal(state.ErrorDocument) {
		website := garage.UpdateBucketWebsiteAccess{Enabled: plan.WebsiteAccess.ValueBool()}
		if website.Enabled {
			if !plan.IndexDocument.IsUnknown() {
				website.IndexDocument = plan.IndexDocument.ValueStringPointer()
			}
			if !plan.ErrorDocument.IsUnknown() {
				website.ErrorDocument = plan.ErrorDocument.ValueStringPointer()
			}
		}
		updateBody.WebsiteAccess = &website
	}
	if legacy || !plan.MaxSize.Equal(state.MaxSize) || !plan.MaxObjects.Equal(state.MaxObjects) {
		quotas := &garage.ApiBucketQuotas{}
		if !plan.MaxSize.IsUnknown() {
			quotas.MaxSize = plan.MaxSize.ValueInt64Pointer()
		}
		if !plan.MaxObjects.IsUnknown() {
			quotas.MaxObjects = plan.MaxObjects.ValueInt64Pointer()
		}
		updateBody.Quotas = quotas
	}

	bucketID := state.ID.ValueString()
	corsChanged := !plan.CorsRules.IsNull() && !plan.CorsRules.Equal(state.CorsRules)
	lifecycleChanged := !plan.LifecycleRules.IsNull() && !plan.LifecycleRules.Equal(state.LifecycleRules)
	if corsChanged {
		rules, diags := bucketCORSRequest(ctx, plan.CorsRules)
		resp.Diagnostics.Append(diags...)
		updateBody.CorsRules = rules
	}
	if lifecycleChanged {
		rules, diags := bucketLifecycleRequest(ctx, plan.LifecycleRules)
		resp.Diagnostics.Append(diags...)
		if !state.LifecycleRules.IsNull() && !diags.HasError() && bucketLifecycleMatches(ctx, rules, state.LifecycleRules) {
			// Equivalent date spellings or empty filters only change Terraform state.
			lifecycleChanged = false
		} else {
			updateBody.LifecycleRules = rules
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	var bucket *garage.GetBucketInfoResponse
	if corsChanged || lifecycleChanged {
		policy := bucketPolicyName(lifecycleChanged)
		if err := r.checkBucketPolicySupport(ctx, policy); err != nil {
			resp.Diagnostics.AddError("Cannot manage bucket "+policy, err.Error())
			return
		}
		adoptCORS := corsChanged && state.CorsRules.IsNull()
		adoptLifecycle := lifecycleChanged && state.LifecycleRules.IsNull()
		if adoptCORS || adoptLifecycle {
			var err error
			bucket, err = r.readBucketSettings(ctx, bucketID)
			if err != nil {
				resp.Diagnostics.AddError("Error reading bucket before managing its policy", err.Error())
				return
			}
			if adoptCORS && bucketCORSMatches(ctx, bucket, plan.CorsRules) {
				updateBody.CorsRules = nil
			}
			if adoptLifecycle {
				if bucket.LifecycleRules == nil {
					if err := r.checkBucketPolicySupport(ctx, "lifecycle"); err != nil {
						resp.Diagnostics.AddError("Cannot read bucket lifecycle policy", err.Error())
						return
					}
				}
				if bucketLifecycleMatches(ctx, bucket.LifecycleRules, plan.LifecycleRules) {
					updateBody.LifecycleRules = nil
				}
			}
		}
	}

	switch {
	case updateBody.CorsRules != nil || updateBody.LifecycleRules != nil:
		var err error
		bucket, err = r.updateBucketPolicies(ctx, bucketID, updateBody, plan)
		if err != nil {
			resp.Diagnostics.AddError("Error updating bucket policy", err.Error())
			return
		}
	case updateBody.WebsiteAccess != nil || updateBody.Quotas != nil:
		updateResp, err := r.client.Inner().UpdateBucketWithResponse(ctx, &garage.UpdateBucketParams{Id: bucketID}, updateBody)
		if err != nil {
			resp.Diagnostics.AddError("Error updating bucket", err.Error())
			return
		}
		if updateResp.JSON200 == nil {
			resp.Diagnostics.AddError("Error updating bucket", fmt.Sprintf("unexpected status: %s", updateResp.Status()))
			return
		}
		bucket = updateResp.JSON200
	case bucket == nil:
		var err error
		bucket, err = r.readBucketSettings(ctx, bucketID)
		if err != nil {
			resp.Diagnostics.AddError("Error reading bucket", err.Error())
			return
		}
	}
	r.mapBucketToState(bucket, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *BucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state BucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deleteResp, err := r.client.Inner().DeleteBucketWithResponse(ctx, &garage.DeleteBucketParams{
		Id: state.ID.ValueString(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Error deleting bucket", err.Error())
		return
	}

	switch statusCode := deleteResp.HTTPResponse.StatusCode; statusCode {
	case 204, 200:
		// Success
	case 404:
		// Already gone
	case 400:
		resp.Diagnostics.AddError("Cannot delete bucket",
			"Bucket is not empty. Delete all objects before destroying the bucket resource.")
	default:
		resp.Diagnostics.AddError("Error deleting bucket",
			fmt.Sprintf("unexpected status: %s, body: %s", deleteResp.Status(), string(deleteResp.Body)))
	}
}

func (r *BucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *BucketResource) mapBucketToState(bucket *garage.GetBucketInfoResponse, state *BucketResourceModel) {
	state.ID = types.StringValue(bucket.Id)
	state.Created = types.StringValue(bucket.Created.Format("2006-01-02T15:04:05Z"))
	state.WebsiteAccess = types.BoolValue(bucket.WebsiteAccess)
	state.Objects = types.Int64Value(bucket.Objects)
	state.Bytes = types.Int64Value(bucket.Bytes)
	state.UnfinishedUploads = types.Int64Value(bucket.UnfinishedUploads)
	state.UnfinishedMultipartUploads = types.Int64Value(bucket.UnfinishedMultipartUploads)
	state.UnfinishedMultipartUploadParts = types.Int64Value(bucket.UnfinishedMultipartUploadParts)
	state.UnfinishedMultipartUploadBytes = types.Int64Value(bucket.UnfinishedMultipartUploadBytes)

	if bucket.WebsiteConfig != nil {
		state.IndexDocument = types.StringValue(bucket.WebsiteConfig.IndexDocument)
		if bucket.WebsiteConfig.ErrorDocument != nil {
			state.ErrorDocument = types.StringValue(*bucket.WebsiteConfig.ErrorDocument)
		} else {
			state.ErrorDocument = types.StringNull()
		}
	} else {
		state.IndexDocument = types.StringNull()
		state.ErrorDocument = types.StringNull()
	}

	if bucket.Quotas.MaxSize != nil {
		state.MaxSize = types.Int64Value(*bucket.Quotas.MaxSize)
	} else {
		state.MaxSize = types.Int64Null()
	}
	if bucket.Quotas.MaxObjects != nil {
		state.MaxObjects = types.Int64Value(*bucket.Quotas.MaxObjects)
	} else {
		state.MaxObjects = types.Int64Null()
	}

	if len(bucket.GlobalAliases) > 0 {
		state.GlobalAlias = types.StringValue(bucket.GlobalAliases[0])
	}
}

type bucketCORSRule struct {
	AllowedOrigins types.List   `tfsdk:"allowed_origins"`
	AllowedMethods types.List   `tfsdk:"allowed_methods"`
	AllowedHeaders types.List   `tfsdk:"allowed_headers"`
	ExposeHeaders  types.List   `tfsdk:"expose_headers"`
	ID             types.String `tfsdk:"id"`
	MaxAgeSeconds  types.Int64  `tfsdk:"max_age_seconds"`
}

var (
	bucketCORSRuleType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"allowed_origins": types.ListType{ElemType: types.StringType},
		"allowed_methods": types.ListType{ElemType: types.StringType},
		"allowed_headers": types.ListType{ElemType: types.StringType},
		"expose_headers":  types.ListType{ElemType: types.StringType},
		"id":              types.StringType,
		"max_age_seconds": types.Int64Type,
	}}
	corsHTTPToken             = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
	corsOrigin                = regexp.MustCompile(`^(?:\*|null|https?://(?:[A-Za-z0-9.*_-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9*]+)?)$`)
	bucketPolicyGarageVersion = regexp.MustCompile(`^v?2\.([0-9]+)\.[0-9]+(?:\+[0-9A-Za-z.-]+)?$`)
)

func bucketCORSSchema() schema.ListNestedAttribute {
	required := func(description string, pattern *regexp.Regexp) schema.ListAttribute {
		return schema.ListAttribute{
			Description: description,
			Required:    true,
			ElementType: types.StringType,
			Validators: []validator.List{
				listvalidator.SizeAtLeast(1),
				listvalidator.ValueStringsAre(stringvalidator.RegexMatches(pattern, "must have a valid HTTP format")),
			},
		}
	}
	optionalHeaders := func(description string) schema.ListAttribute {
		return schema.ListAttribute{
			Description: description,
			Optional:    true,
			ElementType: types.StringType,
			Validators: []validator.List{
				listvalidator.ValueStringsAre(stringvalidator.RegexMatches(corsHTTPToken, "must be a valid HTTP header name")),
			},
		}
	}
	return schema.ListNestedAttribute{
		Description: "Ordered CORS rules on the global bucket alias. Omit to keep the live policy unmanaged, or set an empty list to clear it. Managing rules requires Garage 2.6.0 or a compatible later 2.x release and permission to read GetClusterStatus.",
		Optional:    true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"allowed_origins": required("Allowed browser origins or origin patterns.", corsOrigin),
			"allowed_methods": required("Allowed HTTP request methods.", corsHTTPToken),
			"allowed_headers": optionalHeaders("Request headers allowed by this rule."),
			"expose_headers":  optionalHeaders("Response headers exposed to the browser."),
			"id":              schema.StringAttribute{Description: "Optional Garage CORS rule identifier.", Optional: true},
			"max_age_seconds": schema.Int64Attribute{
				Description: "Maximum age stored in the Garage policy. Garage 2.6.0 does not emit a preflight max-age header.",
				Optional:    true, Validators: []validator.Int64{int64validator.AtLeast(0)},
			},
		}},
	}
}

func bucketCORSRequest(ctx context.Context, value types.List) (*[]garage.CorsRule, diag.Diagnostics) {
	var diags diag.Diagnostics
	if value.IsNull() {
		return nil, diags
	}
	var rules []bucketCORSRule
	diags.Append(value.ElementsAs(ctx, &rules, false)...)
	if diags.HasError() {
		return nil, diags
	}
	wire := make([]garage.CorsRule, 0, len(rules))
	readStrings := func(list types.List) []interface{} {
		var strings []string
		diags.Append(list.ElementsAs(ctx, &strings, false)...)
		values := make([]interface{}, len(strings))
		for i, value := range strings {
			values[i] = value
		}
		return values
	}
	for _, rule := range rules {
		entry := garage.CorsRule{
			AllowedOrigin: readStrings(rule.AllowedOrigins),
			AllowedMethod: readStrings(rule.AllowedMethods),
			MaxAgeSeconds: rule.MaxAgeSeconds.ValueInt64Pointer(),
		}
		if !rule.ID.IsNull() && !rule.ID.IsUnknown() {
			entry.ID = rule.ID.ValueString()
		}
		if !rule.AllowedHeaders.IsNull() {
			headers := readStrings(rule.AllowedHeaders)
			entry.AllowedHeader = &headers
		}
		if !rule.ExposeHeaders.IsNull() {
			headers := readStrings(rule.ExposeHeaders)
			entry.ExposeHeader = &headers
		}
		wire = append(wire, entry)
	}
	return &wire, diags
}

func bucketCORSState(ctx context.Context, wire *[]garage.CorsRule, previous types.List) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	var previousRules []bucketCORSRule
	diags.Append(previous.ElementsAs(ctx, &previousRules, false)...)
	if diags.HasError() {
		return types.ListNull(bucketCORSRuleType), diags
	}
	rules := []bucketCORSRule{}
	if wire != nil {
		for i, entry := range *wire {
			var prior bucketCORSRule
			if i < len(previousRules) {
				prior = previousRules[i]
			}
			readStrings := func(values []interface{}, optional bool, prior types.List) types.List {
				if optional && len(values) == 0 && (prior.IsNull() || len(prior.Elements()) != 0) {
					return types.ListNull(types.StringType)
				}
				elements := make([]attr.Value, 0, len(values))
				for _, value := range values {
					if item, ok := value.(string); ok {
						elements = append(elements, types.StringValue(item))
					} else {
						diags.AddError("Invalid bucket CORS response", "Garage returned a non-string value in a CORS rule.")
						return types.ListNull(types.StringType)
					}
				}
				return types.ListValueMust(types.StringType, elements)
			}
			rule := bucketCORSRule{
				AllowedOrigins: readStrings(entry.AllowedOrigin, false, prior.AllowedOrigins),
				AllowedMethods: readStrings(entry.AllowedMethod, false, prior.AllowedMethods),
				ID:             types.StringNull(),
				MaxAgeSeconds:  types.Int64PointerValue(entry.MaxAgeSeconds),
			}
			var allowedHeaders, exposedHeaders []interface{}
			if entry.AllowedHeader != nil {
				allowedHeaders = *entry.AllowedHeader
			}
			if entry.ExposeHeader != nil {
				exposedHeaders = *entry.ExposeHeader
			}
			rule.AllowedHeaders = readStrings(allowedHeaders, true, prior.AllowedHeaders)
			rule.ExposeHeaders = readStrings(exposedHeaders, true, prior.ExposeHeaders)
			if entry.ID != nil {
				if value, ok := entry.ID.(string); ok {
					rule.ID = types.StringValue(value)
				} else {
					diags.AddError("Invalid bucket CORS response", "Garage returned a non-string CORS rule identifier.")
				}
			}
			rules = append(rules, rule)
		}
	}
	value, conversion := types.ListValueFrom(ctx, bucketCORSRuleType, rules)
	diags.Append(conversion...)
	return value, diags
}

func bucketCORSMatches(ctx context.Context, bucket *garage.GetBucketInfoResponse, wanted types.List) bool {
	actual, diags := bucketCORSState(ctx, bucket.CorsRules, wanted)
	return !diags.HasError() && actual.Equal(wanted)
}

func bucketPolicyName(lifecycle bool) string {
	if lifecycle {
		return "lifecycle"
	}
	return "CORS"
}

func (r *BucketResource) checkBucketPolicySupport(ctx context.Context, policy string) error {
	response, err := r.client.Inner().GetClusterStatusWithResponse(ctx)
	if err != nil {
		return fmt.Errorf("GetClusterStatus could not be read; verify connectivity and the Garage Admin API token's cluster status permission")
	}
	if response.JSON200 == nil {
		return fmt.Errorf("GetClusterStatus returned HTTP %d. Managing %s requires permission to read cluster status", response.StatusCode(), policy)
	}
	if len(response.JSON200.Nodes) == 0 {
		return fmt.Errorf("GetClusterStatus did not report any Garage node versions")
	}
	for _, node := range response.JSON200.Nodes {
		version := ""
		if node.GarageVersion != nil {
			version = *node.GarageVersion
		}
		match := bucketPolicyGarageVersion.FindStringSubmatch(version)
		if len(match) != 2 {
			return fmt.Errorf("a Garage node reported an unknown or incompatible version. %s requires Garage 2.6.0 or a compatible later 2.x release", policy)
		}
		minor, err := strconv.Atoi(match[1])
		if err != nil || minor < 6 {
			return fmt.Errorf("a Garage node is older than Garage 2.6.0, the minimum version for %s", policy)
		}
	}
	return nil
}

func (r *BucketResource) readBucketSettings(ctx context.Context, id string) (*garage.GetBucketInfoResponse, error) {
	resp, err := r.client.Inner().GetBucketInfoWithResponse(ctx, &garage.GetBucketInfoParams{Id: &id})
	if err != nil {
		return nil, fmt.Errorf("GetBucketInfo could not be read for bucket %s", id)
	}
	if resp.JSON200 == nil {
		return nil, fmt.Errorf("GetBucketInfo returned HTTP %d for bucket %s", resp.StatusCode(), id)
	}
	if resp.JSON200.Id != id {
		return nil, fmt.Errorf("GetBucketInfo did not confirm the requested bucket ID %s", id)
	}
	return resp.JSON200, nil
}

func (r *BucketResource) updateBucketPolicies(ctx context.Context, id string, body garage.UpdateBucketRequestBody, plan BucketResourceModel) (*garage.GetBucketInfoResponse, error) {
	resp, err := r.client.Inner().UpdateBucketWithResponse(ctx, &garage.UpdateBucketParams{Id: id}, body)
	var bucket *garage.GetBucketInfoResponse
	var readErr error
	switch {
	case err != nil || resp.StatusCode() >= 500 || (resp.StatusCode() >= 200 && resp.StatusCode() < 300 && resp.JSON200 == nil):
		// Read the known bucket once. A second write could overwrite a later policy.
		bucket, readErr = r.readBucketSettings(ctx, id)
	case resp.JSON200 != nil:
		bucket = resp.JSON200
	default:
		return nil, fmt.Errorf("UpdateBucket returned HTTP %d for bucket %s", resp.StatusCode(), id)
	}

	if bucket != nil && bucket.Id == id && body.LifecycleRules != nil && bucket.LifecycleRules == nil {
		readErr = r.checkBucketPolicySupport(ctx, "lifecycle")
	}
	if readErr == nil && bucket != nil && bucket.Id == id &&
		(body.CorsRules == nil || bucketCORSMatches(ctx, bucket, plan.CorsRules)) &&
		(body.LifecycleRules == nil || bucketLifecycleMatches(ctx, bucket.LifecycleRules, plan.LifecycleRules)) &&
		(body.Quotas == nil || (sameBucketSetting(bucket.Quotas.MaxSize, body.Quotas.MaxSize) &&
			sameBucketSetting(bucket.Quotas.MaxObjects, body.Quotas.MaxObjects))) &&
		(body.WebsiteAccess == nil || websiteSettingsMatch(bucket, body.WebsiteAccess)) {
		return bucket, nil
	}
	recovery := fmt.Sprintf("the requested settings could not be confirmed for bucket %s. Inspect its live settings and reconcile or import this bucket in Terraform state before retrying", id)
	if readErr != nil {
		return nil, fmt.Errorf("%s: %w", recovery, readErr)
	}
	return nil, fmt.Errorf("%s", recovery)
}

func sameBucketSetting[T comparable](actual, wanted *T) bool {
	if actual == nil || wanted == nil {
		return actual == nil && wanted == nil
	}
	return *actual == *wanted
}

func websiteSettingsMatch(bucket *garage.GetBucketInfoResponse, wanted *garage.UpdateBucketWebsiteAccess) bool {
	if bucket.WebsiteAccess != wanted.Enabled {
		return false
	}
	if !wanted.Enabled {
		return true
	}
	return bucket.WebsiteConfig != nil && wanted.IndexDocument != nil &&
		bucket.WebsiteConfig.IndexDocument == *wanted.IndexDocument &&
		sameBucketSetting(bucket.WebsiteConfig.ErrorDocument, wanted.ErrorDocument)
}
