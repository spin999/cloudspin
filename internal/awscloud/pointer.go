package awscloud

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	kvs "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	"github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore/types"
	"github.com/aws/smithy-go"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

const liveKey = "live_release"

var kvsOptions func(*kvs.Options)

type Pointer struct{}

var _ engine.LivePointer = Pointer{}

type store struct {
	client *kvs.Client
	arn    string
	login  login
}

func openStore(ctx context.Context, site engine.Site) (store, error) {
	arn, region := site.Outputs["kvs_arn"], site.Outputs["region"]
	if arn == "" || region == "" {
		return store{}, domain.Errorf(domain.CodeInvalidInput, "The site has no KeyValueStore or region output. Run getspin deploy to finish the setup.")
	}
	cfg, l, _, err := loadConfig(ctx, region)
	if err != nil {
		return store{}, err
	}
	var options []func(*kvs.Options)
	if kvsOptions != nil {
		options = append(options, kvsOptions)
	}
	return store{client: kvs.NewFromConfig(cfg, options...), arn: arn, login: l}, nil
}

func (Pointer) Read(ctx context.Context, site engine.Site) (engine.LiveRelease, error) {
	s, err := openStore(ctx, site)
	if err != nil {
		return engine.LiveRelease{}, err
	}
	described, err := s.client.DescribeKeyValueStore(ctx, &kvs.DescribeKeyValueStoreInput{KvsARN: aws.String(s.arn)})
	if err != nil {
		return engine.LiveRelease{}, s.readFailed(ctx, err)
	}
	live := engine.LiveRelease{Version: aws.ToString(described.ETag)}
	out, err := s.client.GetKey(ctx, &kvs.GetKeyInput{KvsARN: aws.String(s.arn), Key: aws.String(liveKey)})
	var missing *types.ResourceNotFoundException
	switch {
	case errors.As(err, &missing):
		return live, nil
	case err != nil:
		return engine.LiveRelease{}, s.readFailed(ctx, err)
	}
	live.ReleaseID = domain.ReleaseID(aws.ToString(out.Value))
	if !live.ReleaseID.Valid() {
		return engine.LiveRelease{}, &domain.Error{Code: domain.CodeStateInvalid, Message: "The live release in the KeyValueStore is not a release ID."}
	}
	return live, nil
}

func (Pointer) Write(ctx context.Context, site engine.Site, to domain.ReleaseID, ifVersion string) error {
	if !to.Valid() {
		return domain.Errorf(domain.CodeInvalidInput, "The release ID must look like rel_...")
	}
	if ifVersion == "" {
		return domain.Errorf(domain.CodeInvalidInput, "The live release version is required.")
	}
	s, err := openStore(ctx, site)
	if err != nil {
		return err
	}
	_, err = s.client.PutKey(ctx, &kvs.PutKeyInput{KvsARN: aws.String(s.arn), Key: aws.String(liveKey), Value: aws.String(string(to)), IfMatch: aws.String(ifVersion)})
	var api smithy.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &api) && preconditionFailed(api):
		return &domain.Error{
			Code:     domain.CodeLiveReleaseChanged,
			Message:  "The live release was changed by someone else since getSpin read it.",
			NextStep: "Run getspin status to see what is live now.",
		}
	}
	return s.failed(ctx, err)
}

func preconditionFailed(api smithy.APIError) bool {
	if api.ErrorCode() != "ValidationException" && api.ErrorCode() != "ConflictException" {
		return false
	}
	message := strings.ToLower(api.ErrorMessage())
	return strings.Contains(message, "pre-condition") || strings.Contains(message, "precondition")
}

func (s store) failed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return awsFailed(s.login, domain.CodePublishFailed, "Could not change the live release in the KeyValueStore.", err)
}

func (s store) readFailed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return awsFailed(s.login, domain.CodeRemoteUnreachable, "Could not read the live release from the KeyValueStore.", err)
}
