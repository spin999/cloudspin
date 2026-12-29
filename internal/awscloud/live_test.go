package awscloud

import (
	"context"
	"os"
	"testing"

	"getspin/internal/domain"
)

func TestIdentifyLive(t *testing.T) {
	if os.Getenv("GETSPIN_TEST_AWS") == "" {
		t.Skip("set GETSPIN_TEST_AWS=1 to check against a real AWS account")
	}
	live := target(os.Getenv("GETSPIN_TEST_AWS_ACCOUNT"))
	live.Region = os.Getenv("GETSPIN_TEST_AWS_REGION")
	auth, err := Identity{}.Identify(context.Background(), live)
	if err != nil {
		t.Fatal(err)
	}
	if auth.AccountID != live.AccountID || auth.Identity == "" {
		t.Errorf("auth = %+v", auth)
	}
	wrong := live
	wrong.AccountID = "000000000000"
	if _, err := (Identity{}).Identify(context.Background(), wrong); !domain.HasCode(err, domain.CodeAccountMismatch) {
		t.Errorf("err = %v, want ACCOUNT_MISMATCH", err)
	}
}
