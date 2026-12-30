package awscloud

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

var cloudfrontOptions func(*cloudfront.Options)

type Finder struct{}

func (Finder) Types() []string {
	return []string{"aws_s3_bucket", "aws_cloudfront_distribution", "aws_cloudfront_origin_access_control", "aws_cloudfront_function", "aws_cloudfront_key_value_store"}
}

func (Finder) Managed(ctx context.Context, target engine.CloudTarget) ([]engine.CloudResource, error) {
	cfg, l, _, err := loadConfig(ctx, target.Region)
	if err != nil {
		return nil, err
	}
	bucket := target.Project + "-" + target.AccountID
	var found []engine.CloudResource
	exists, err := bucketExists(ctx, s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = pathStyle }), bucket)
	if err != nil {
		return nil, awsFailed(l, domain.CodeRemoteUnreachable, "getSpin could not check for the bucket "+bucket+".", err)
	}
	if exists {
		found = append(found, engine.CloudResource{Type: "aws_s3_bucket", ID: bucket})
	}
	var options []func(*cloudfront.Options)
	if cloudfrontOptions != nil {
		options = append(options, cloudfrontOptions)
	}
	cf := cloudfront.NewFromConfig(cfg, options...)
	more, err := cloudFront(ctx, cf, target.Project, bucket)
	if err != nil {
		return nil, awsFailed(l, domain.CodeRemoteUnreachable, "getSpin could not list the CloudFront resources.", err)
	}
	return append(found, more...), nil
}

func bucketExists(ctx context.Context, client *s3.Client, name string) (bool, error) {
	_, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(name)})
	if err == nil {
		return true, nil
	}
	var api smithy.APIError
	if errors.As(err, &api) && (api.ErrorCode() == "NotFound" || api.ErrorCode() == "NoSuchBucket") {
		return false, nil
	}
	return false, err
}

func cloudFront(ctx context.Context, cf *cloudfront.Client, project, bucket string) ([]engine.CloudResource, error) {
	var found []engine.CloudResource
	origin := bucket + ".s3."
	for marker := (*string)(nil); ; {
		out, err := cf.ListDistributions(ctx, &cloudfront.ListDistributionsInput{Marker: marker})
		if err != nil {
			return nil, err
		}
		list := out.DistributionList
		for _, d := range list.Items {
			if d.Origins == nil {
				continue
			}
			for _, o := range d.Origins.Items {
				if strings.HasPrefix(aws.ToString(o.DomainName), origin) {
					found = append(found, engine.CloudResource{Type: "aws_cloudfront_distribution", ID: aws.ToString(d.Id)})
					break
				}
			}
		}
		if marker = list.NextMarker; !aws.ToBool(list.IsTruncated) || marker == nil {
			break
		}
	}
	for marker := (*string)(nil); ; {
		out, err := cf.ListOriginAccessControls(ctx, &cloudfront.ListOriginAccessControlsInput{Marker: marker})
		if err != nil {
			return nil, err
		}
		list := out.OriginAccessControlList
		for _, o := range list.Items {
			if aws.ToString(o.Name) == project {
				found = append(found, engine.CloudResource{Type: "aws_cloudfront_origin_access_control", ID: aws.ToString(o.Id)})
			}
		}
		if marker = list.NextMarker; !aws.ToBool(list.IsTruncated) || marker == nil {
			break
		}
	}
	for marker := (*string)(nil); ; {
		out, err := cf.ListFunctions(ctx, &cloudfront.ListFunctionsInput{Marker: marker})
		if err != nil {
			return nil, err
		}
		list := out.FunctionList
		for _, f := range list.Items {
			if aws.ToString(f.Name) == project+"-router" {
				found = append(found, engine.CloudResource{Type: "aws_cloudfront_function", ID: project + "-router"})
			}
		}
		if marker = list.NextMarker; marker == nil || *marker == "" {
			break
		}
	}
	for marker := (*string)(nil); ; {
		out, err := cf.ListKeyValueStores(ctx, &cloudfront.ListKeyValueStoresInput{Marker: marker})
		if err != nil {
			return nil, err
		}
		list := out.KeyValueStoreList
		for _, k := range list.Items {
			if aws.ToString(k.Name) == project+"-live" {
				found = append(found, engine.CloudResource{Type: "aws_cloudfront_key_value_store", ID: aws.ToString(k.Id)})
			}
		}
		if marker = list.NextMarker; marker == nil || *marker == "" {
			break
		}
	}
	return found, nil
}
