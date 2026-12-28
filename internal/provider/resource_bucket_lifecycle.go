package provider

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/vhco-pro/terraform-provider-garage/internal/garage"
)

const lifecycleDateLayout = "2006-01-02"

type bucketLifecycleRule struct {
	ID         types.String               `tfsdk:"id"`
	Enabled    types.Bool                 `tfsdk:"enabled"`
	Filter     *bucketLifecycleFilter     `tfsdk:"filter"`
	Expiration *bucketLifecycleExpiration `tfsdk:"expiration"`
	Abort      *bucketLifecycleAbort      `tfsdk:"abort_incomplete_multipart_upload"`
}

type bucketLifecycleFilter struct {
	Prefix      types.String `tfsdk:"prefix"`
	GreaterThan types.Int64  `tfsdk:"object_size_greater_than"`
	LessThan    types.Int64  `tfsdk:"object_size_less_than"`
}

type bucketLifecycleExpiration struct {
	Days types.Int64  `tfsdk:"days"`
	Date types.String `tfsdk:"date"`
}

type bucketLifecycleAbort struct {
	Days types.Int64 `tfsdk:"days_after_initiation"`
}

var bucketLifecycleRuleType = bucketLifecycleSchema().NestedObject.Type()

func bucketLifecycleSchema() schema.ListNestedAttribute {
	return schema.ListNestedAttribute{
		Description: "Ordered object lifecycle rules. Omit to keep the live policy unmanaged, or set an empty list to clear it. Managing the policy requires Garage 2.6.0 or a compatible later 2.x release and permission to read GetClusterStatus. Use a direct Admin endpoint or a proxy that routes exclusively to compatible nodes in the same cluster.",
		Optional:    true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"id":      schema.StringAttribute{Description: "Optional Garage lifecycle rule identifier.", Optional: true},
			"enabled": schema.BoolAttribute{Description: "Whether Garage should evaluate the rule.", Required: true},
			"filter": schema.SingleNestedAttribute{
				Description: "All specified conditions must match. An omitted or empty filter matches every key and size. An abort rule supports only a prefix filter.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"prefix":                   schema.StringAttribute{Description: "Object key prefix.", Optional: true},
					"object_size_greater_than": schema.Int64Attribute{Description: "Match objects strictly larger than this size in bytes.", Optional: true},
					"object_size_less_than":    schema.Int64Attribute{Description: "Match objects strictly smaller than this size in bytes.", Optional: true},
				},
			},
			"expiration": schema.SingleNestedAttribute{
				Description: "Permanently expire matching objects, including existing objects. Specify exactly one of days and date.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"days": schema.Int64Attribute{Description: "Positive age in days, counted from the UTC day after the object timestamp.", Optional: true},
					"date": schema.StringAttribute{Description: "Calendar date in YYYY-MM-DD or YYYY-MM-DDT00:00:00Z format. A past date can expire existing objects during the next scan.", Optional: true},
				},
			},
			"abort_incomplete_multipart_upload": schema.SingleNestedAttribute{
				Description: "Permanently abort incomplete matching multipart uploads after the specified age.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"days_after_initiation": schema.Int64Attribute{Description: "Positive age in days, counted from the UTC day after upload initiation.", Required: true},
				},
			},
		}},
	}
}

func (r *BucketResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var value types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("lifecycle_rules"), &value)...)
	if resp.Diagnostics.HasError() || value.IsNull() || value.IsUnknown() {
		return
	}
	// Check the known rules now, including when another rule has apply-time values.
	for i, element := range value.Elements() {
		tfValue, err := element.ToTerraformValue(ctx)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("lifecycle_rules").AtListIndex(i), "Invalid lifecycle rule", err.Error())
			continue
		}
		if tfValue.IsFullyKnown() {
			_, diags := bucketLifecycleRuleRequest(ctx, element, i)
			resp.Diagnostics.Append(diags...)
		}
	}
}

func bucketLifecycleRequest(ctx context.Context, value types.List) (*[]garage.LifecycleRule, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if value.IsNull() {
		return nil, diagnostics
	}
	if value.IsUnknown() {
		diagnostics.AddAttributeError(path.Root("lifecycle_rules"), "Unknown lifecycle policy", "Garage requires a known policy before modifying a bucket.")
		return nil, diagnostics
	}
	rules := make([]garage.LifecycleRule, 0, len(value.Elements()))
	for i, element := range value.Elements() {
		rule, diags := bucketLifecycleRuleRequest(ctx, element, i)
		diagnostics.Append(diags...)
		rules = append(rules, rule)
	}
	return &rules, diagnostics
}

func bucketLifecycleRuleRequest(ctx context.Context, value attr.Value, index int) (garage.LifecycleRule, diag.Diagnostics) {
	var diags diag.Diagnostics
	var wire garage.LifecycleRule
	rulePath := path.Root("lifecycle_rules").AtListIndex(index)
	object, ok := value.(types.Object)
	if !ok {
		diags.AddAttributeError(rulePath, "Invalid lifecycle rule", "Each garage_bucket lifecycle rule must be an object.")
		return wire, diags
	}
	tfValue, err := object.ToTerraformValue(ctx)
	if err != nil || object.IsNull() || !tfValue.IsFullyKnown() {
		diags.AddAttributeError(rulePath, "Invalid lifecycle rule", "Each garage_bucket lifecycle rule must be a known object.")
		return wire, diags
	}
	var rule bucketLifecycleRule
	diags.Append(object.As(ctx, &rule, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return wire, diags
	}

	if rule.Enabled.IsNull() {
		diags.AddAttributeError(rulePath.AtName("enabled"), "Missing lifecycle rule status", "Set enabled to true or false.")
	}
	wire.Status = "Disabled"
	if rule.Enabled.ValueBool() {
		wire.Status = "Enabled"
	}
	if !rule.ID.IsNull() {
		wire.ID = rule.ID.ValueString()
	}

	if rule.Filter != nil {
		filter := rule.Filter
		bounds := !filter.GreaterThan.IsNull() || !filter.LessThan.IsNull()
		if filter.GreaterThan.ValueInt64() < 0 || filter.LessThan.ValueInt64() < 0 ||
			(!filter.GreaterThan.IsNull() && !filter.LessThan.IsNull() &&
				filter.LessThan.ValueInt64()-filter.GreaterThan.ValueInt64() <= 1) {
			diags.AddAttributeError(rulePath.AtName("filter"), "Invalid object size bounds", "Use nonnegative sizes and, when setting both bounds, leave room for at least one whole-byte size between them.")
		}
		if bounds && rule.Abort != nil {
			diags.AddAttributeError(rulePath.AtName("filter"), "Invalid multipart upload filter", "Garage ignores size bounds when aborting uploads. Use a prefix-only filter for multipart cleanup.")
		}
		var conditions int
		filterBody := &garage.LifecycleFilter{
			ObjectSizeGreaterThan: filter.GreaterThan.ValueInt64Pointer(),
			ObjectSizeLessThan:    filter.LessThan.ValueInt64Pointer(),
		}
		if !filter.Prefix.IsNull() {
			filterBody.Prefix = filter.Prefix.ValueString()
			conditions++
		}
		if filterBody.ObjectSizeGreaterThan != nil {
			conditions++
		}
		if filterBody.ObjectSizeLessThan != nil {
			conditions++
		}
		switch {
		case conditions > 1:
			wire.Filter = &garage.LifecycleFilter{And: filterBody}
		case conditions == 1:
			wire.Filter = filterBody
		}
	}

	if rule.Expiration == nil && rule.Abort == nil {
		diags.AddAttributeError(rulePath, "Missing lifecycle action", "Configure an expiration or an abort_incomplete_multipart_upload action.")
	}
	if rule.Expiration != nil {
		expiry := rule.Expiration
		expiryPath := rulePath.AtName("expiration")
		wire.Expiration = &garage.LifecycleExpiration{Days: expiry.Days.ValueInt64Pointer()}
		if expiry.Days.IsNull() == expiry.Date.IsNull() {
			diags.AddAttributeError(expiryPath, "Invalid lifecycle expiration", "Set exactly one of days or date.")
		}
		if !expiry.Days.IsNull() && !validLifecycleDays(expiry.Days.ValueInt64()) {
			diags.AddAttributeError(expiryPath.AtName("days"), "Invalid lifecycle age", "Set days to a value from 1 to 2147483647.")
		}
		if !expiry.Date.IsNull() {
			date := lifecycleCalendarDate(expiry.Date.ValueString())
			if _, err := time.Parse(lifecycleDateLayout, date); err != nil {
				diags.AddAttributeError(expiryPath.AtName("date"), "Invalid lifecycle date", "Use a valid YYYY-MM-DD date or a YYYY-MM-DDT00:00:00Z timestamp.")
			}
			wire.Expiration.Date = date
		}
	}
	if rule.Abort != nil {
		days := rule.Abort.Days.ValueInt64()
		if !validLifecycleDays(days) {
			diags.AddAttributeError(rulePath.AtName("abort_incomplete_multipart_upload").AtName("days_after_initiation"),
				"Invalid multipart upload age", "Set days_after_initiation to a value from 1 to 2147483647.")
		}
		wire.AbortIncompleteMultipartUpload = &garage.LifecycleAbortIncompleteMpu{DaysAfterInitiation: days}
	}
	return wire, diags
}

func validLifecycleDays(days int64) bool {
	return days > 0 && days <= math.MaxInt32
}

func lifecycleCalendarDate(value string) string {
	return strings.TrimSuffix(value, "T00:00:00Z")
}

func bucketLifecycleState(ctx context.Context, wire *[]garage.LifecycleRule, previous types.List) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	var prior []bucketLifecycleRule
	diags.Append(previous.ElementsAs(ctx, &prior, false)...)
	if diags.HasError() {
		return types.ListNull(bucketLifecycleRuleType), diags
	}
	rules := []bucketLifecycleRule{}
	if wire != nil {
		rules = make([]bucketLifecycleRule, 0, len(*wire))
		for i, entry := range *wire {
			var priorRule bucketLifecycleRule
			if i < len(prior) {
				priorRule = prior[i]
			}
			rule, err := bucketLifecycleRuleFromAPI(entry, priorRule)
			if err != nil {
				diags.AddAttributeError(path.Root("lifecycle_rules").AtListIndex(i), "Invalid Garage lifecycle response", err.Error())
				return types.ListNull(bucketLifecycleRuleType), diags
			}
			rules = append(rules, rule)
		}
	}
	state, conversion := types.ListValueFrom(ctx, bucketLifecycleRuleType, rules)
	diags.Append(conversion...)
	return state, diags
}

func bucketLifecycleRuleFromAPI(wire garage.LifecycleRule, prior bucketLifecycleRule) (bucketLifecycleRule, error) {
	var rule bucketLifecycleRule
	status, ok := wire.Status.(string)
	if !ok || (status != "Enabled" && status != "Disabled") {
		return rule, fmt.Errorf("unknown rule status in the Garage lifecycle response")
	}
	rule.Enabled = types.BoolValue(status == "Enabled")

	var err error
	rule.ID, err = lifecycleString(wire.ID)
	if err != nil {
		return rule, fmt.Errorf("reading rule ID: %w", err)
	}
	filter := wire.Filter
	if filter != nil && filter.And != nil {
		if filter.And.And != nil || filter.Prefix != nil || filter.ObjectSizeGreaterThan != nil || filter.ObjectSizeLessThan != nil {
			return rule, fmt.Errorf("invalid filter conjunction in the Garage lifecycle response")
		}
		filter = filter.And
	}
	if filter != nil && (filter.Prefix != nil || filter.ObjectSizeGreaterThan != nil || filter.ObjectSizeLessThan != nil) {
		prefix, err := lifecycleString(filter.Prefix)
		if err != nil {
			return rule, fmt.Errorf("reading rule prefix: %w", err)
		}
		rule.Filter = &bucketLifecycleFilter{
			Prefix:      prefix,
			GreaterThan: types.Int64PointerValue(filter.ObjectSizeGreaterThan),
			LessThan:    types.Int64PointerValue(filter.ObjectSizeLessThan),
		}
	} else if prior.Filter != nil && prior.Filter.Prefix.IsNull() && prior.Filter.GreaterThan.IsNull() && prior.Filter.LessThan.IsNull() {
		rule.Filter = prior.Filter
	}
	if wire.Expiration != nil {
		date, err := lifecycleString(wire.Expiration.Date)
		if err != nil {
			return rule, fmt.Errorf("reading expiration date: %w", err)
		}
		if !date.IsNull() {
			calendarDate := lifecycleCalendarDate(date.ValueString())
			switch {
			case prior.Expiration != nil && !prior.Expiration.Date.IsNull() &&
				lifecycleCalendarDate(prior.Expiration.Date.ValueString()) == calendarDate:
				date = prior.Expiration.Date
			default:
				date = types.StringValue(calendarDate)
			}
		}
		rule.Expiration = &bucketLifecycleExpiration{Days: types.Int64PointerValue(wire.Expiration.Days), Date: date}
	}
	if wire.AbortIncompleteMultipartUpload != nil {
		rule.Abort = &bucketLifecycleAbort{Days: types.Int64Value(wire.AbortIncompleteMultipartUpload.DaysAfterInitiation)}
	}
	return rule, nil
}

func lifecycleString(value any) (types.String, error) {
	if value == nil {
		return types.StringNull(), nil
	}
	if text, ok := value.(string); ok {
		return types.StringValue(text), nil
	}
	return types.StringNull(), fmt.Errorf("expected a string in the lifecycle response")
}

func bucketLifecycleMatches(ctx context.Context, wire *[]garage.LifecycleRule, wanted types.List) bool {
	actual, diags := bucketLifecycleState(ctx, wire, wanted)
	return !diags.HasError() && actual.Equal(wanted)
}
