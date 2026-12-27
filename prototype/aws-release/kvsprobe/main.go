package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	kvs "github.com/aws/aws-sdk-go-v2/service/cloudfrontkeyvaluestore"
	"github.com/aws/smithy-go"
)

const key = "live_release"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: kvsprobe <kvs-arn>")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, arn string) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return err
	}
	fmt.Println("credentials", creds.Source, "temporary", creds.CanExpire)

	client := kvs.NewFromConfig(cfg)
	store, err := client.DescribeKeyValueStore(ctx, &kvs.DescribeKeyValueStoreInput{KvsARN: aws.String(arn)})
	if err != nil {
		return err
	}
	etag := aws.ToString(store.ETag)
	fmt.Println("etag", etag)

	live, err := get(ctx, client, arn)
	if err != nil {
		return err
	}
	fmt.Println("live", live)

	if err := put(ctx, client, arn, live, etag); err != nil {
		return err
	}
	fmt.Println("put ok")

	var apiErr smithy.APIError
	if err := put(ctx, client, arn, live, etag); !errors.As(err, &apiErr) {
		return fmt.Errorf("stale put was not refused: %v", err)
	}
	fmt.Println("stale put refused", apiErr.ErrorCode(), apiErr.ErrorMessage())

	after, err := get(ctx, client, arn)
	if err != nil {
		return err
	}
	if after != live {
		return fmt.Errorf("live changed from %s to %s", live, after)
	}
	fmt.Println("live", after)
	return nil
}

func get(ctx context.Context, client *kvs.Client, arn string) (string, error) {
	out, err := client.GetKey(ctx, &kvs.GetKeyInput{KvsARN: aws.String(arn), Key: aws.String(key)})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.Value), nil
}

func put(ctx context.Context, client *kvs.Client, arn, value, etag string) error {
	_, err := client.PutKey(ctx, &kvs.PutKeyInput{
		KvsARN: aws.String(arn), Key: aws.String(key), Value: aws.String(value), IfMatch: aws.String(etag),
	})
	return err
}
