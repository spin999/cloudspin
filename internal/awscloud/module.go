package awscloud

import (
	"embed"
	"encoding/json/v2"
	"io/fs"

	"getspin/internal/artifact"
	"getspin/internal/domain"
	"getspin/internal/engine"
)

const ModuleVersion = "2"

//go:embed all:module
var moduleFiles embed.FS

var releasePermissions = []string{
	"s3:PutObject", "s3:GetObject", "s3:ListBucket", "s3:DeleteObject",
	"cloudfront-keyvaluestore:DescribeKeyValueStore", "cloudfront-keyvaluestore:GetKey", "cloudfront-keyvaluestore:PutKey",
}

var setupPermissions = []string{
	"s3:CreateBucket", "s3:DeleteBucket", "s3:ListBucket", "s3:ListBucketVersions", "s3:DeleteObject", "s3:DeleteObjectVersion",
	"s3:GetBucketAcl", "s3:GetBucketCORS", "s3:GetBucketLocation", "s3:GetBucketLogging", "s3:GetBucketObjectLockConfiguration",
	"s3:GetBucketOwnershipControls", "s3:GetBucketPolicy", "s3:GetBucketPublicAccessBlock", "s3:GetBucketRequestPayment",
	"s3:GetBucketTagging", "s3:GetBucketVersioning", "s3:GetBucketWebsite", "s3:GetAccelerateConfiguration",
	"s3:GetEncryptionConfiguration", "s3:GetLifecycleConfiguration", "s3:GetReplicationConfiguration",
	"s3:PutBucketPolicy", "s3:DeleteBucketPolicy", "s3:PutBucketPublicAccessBlock", "s3:PutBucketOwnershipControls",
	"s3:PutEncryptionConfiguration", "s3:PutBucketTagging",
	"cloudfront:CreateOriginAccessControl", "cloudfront:GetOriginAccessControl", "cloudfront:UpdateOriginAccessControl", "cloudfront:DeleteOriginAccessControl",
	"cloudfront:CreateFunction", "cloudfront:DescribeFunction", "cloudfront:GetFunction", "cloudfront:UpdateFunction", "cloudfront:PublishFunction", "cloudfront:DeleteFunction",
	"cloudfront:CreateKeyValueStore", "cloudfront:DescribeKeyValueStore", "cloudfront:UpdateKeyValueStore", "cloudfront:DeleteKeyValueStore",
	"cloudfront:CreateDistribution", "cloudfront:CreateDistributionWithTags", "cloudfront:GetDistribution", "cloudfront:UpdateDistribution", "cloudfront:DeleteDistribution",
	"cloudfront:TagResource", "cloudfront:UntagResource", "cloudfront:ListTagsForResource",
	"cloudfront:ListDistributions", "cloudfront:ListOriginAccessControls", "cloudfront:ListFunctions", "cloudfront:ListKeyValueStores",
}

type Module struct{}

func (Module) Module(target engine.CloudTarget) (engine.Module, error) {
	is := target.Validate()
	is.Check(domain.ValidProjectName(target.Project), "project", "must be a valid project name")
	is.Check(target.Routing.Valid(), "routing", "must be spa or multi_page")
	if err := is.Err(domain.CodeInvalidInput, "The cloud target"); err != nil {
		return engine.Module{}, err
	}
	files, err := fs.Sub(moduleFiles, "module")
	if err != nil {
		return engine.Module{}, err
	}
	rule := artifact.ContentHashRule(target.Framework)
	return engine.Module{
		Files:   files,
		Version: ModuleVersion,
		Variables: map[string]string{
			"account_id":       target.AccountID,
			"region":           target.Region,
			"project":          target.Project,
			"routing":          string(target.Routing),
			"hashed_pattern":   jsString(rule.Pattern),
			"bundle_pattern":   jsString(rule.Bundle),
			"ordinary_pattern": jsString(rule.Ordinary),
		},
		SetupPermissions:   setupPermissions,
		ReleasePermissions: releasePermissions,
	}, nil
}

func jsString(s string) string {
	if s == "" {
		return "null"
	}
	data, _ := json.Marshal(s)
	return string(data)
}
