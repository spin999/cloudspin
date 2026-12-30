package awscloud

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

type cloudFake struct {
	bucket   bool
	theirs   bool
	failList bool
}

func (c cloudFake) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/xml")
	if c.failList && r.Method == http.MethodGet {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `<ErrorResponse><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>denied</Message></Error></ErrorResponse>`)
		return
	}
	name, origin := "shop", "shop-123456789012.s3.ap-south-1.amazonaws.com"
	if c.theirs {
		name, origin = "other", "other-123456789012.s3.ap-south-1.amazonaws.com"
	}
	switch {
	case r.Method == http.MethodHead:
		if c.bucket && r.URL.Path == "/shop-123456789012" {
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case r.URL.Path == "/2020-05-31/distribution" && r.URL.Query().Get("Marker") == "":
		fmt.Fprint(w, `<DistributionList><IsTruncated>true</IsTruncated><NextMarker>page2</NextMarker><Items><DistributionSummary><Id>EUNRELATED</Id><Origins><Quantity>1</Quantity><Items><Origin><Id>o</Id><DomainName>else.s3.ap-south-1.amazonaws.com</DomainName></Origin></Items></Origins></DistributionSummary></Items></DistributionList>`)
	case r.URL.Path == "/2020-05-31/distribution":
		fmt.Fprintf(w, `<DistributionList><IsTruncated>false</IsTruncated><Items><DistributionSummary><Id>EDIST</Id><Origins><Quantity>1</Quantity><Items><Origin><Id>o</Id><DomainName>%s</DomainName></Origin></Items></Origins></DistributionSummary></Items></DistributionList>`, origin)
	case r.URL.Path == "/2020-05-31/origin-access-control":
		fmt.Fprintf(w, `<OriginAccessControlList><IsTruncated>false</IsTruncated><Items><OriginAccessControlSummary><Id>EOAC</Id><Name>%s</Name></OriginAccessControlSummary></Items></OriginAccessControlList>`, name)
	case r.URL.Path == "/2020-05-31/function":
		fmt.Fprintf(w, `<FunctionList><Items><FunctionSummary><Name>%s-router</Name></FunctionSummary></Items></FunctionList>`, name)
	case r.URL.Path == "/2020-05-31/key-value-store":
		fmt.Fprintf(w, `<KeyValueStoreList><Items><KeyValueStore><Id>kvs-1</Id><Name>%s-live</Name></KeyValueStore></Items></KeyValueStoreList>`, name)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func fakeCloud(t *testing.T, c cloudFake) {
	t.Helper()
	staticKeys(t)
	server := httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL", server.URL)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	pathStyle = true
	t.Cleanup(func() { pathStyle = false })
}

var findTarget = engine.CloudTarget{Provider: domain.ProviderAWS, AccountID: testAccount, Region: "ap-south-1", Project: "shop"}

func TestFinderFindsEveryManagedResource(t *testing.T) {
	fakeCloud(t, cloudFake{bucket: true})
	found, err := Finder{}.Managed(context.Background(), findTarget)
	if err != nil {
		t.Fatal(err)
	}
	want := []engine.CloudResource{
		{Type: "aws_s3_bucket", ID: "shop-123456789012"}, {Type: "aws_cloudfront_distribution", ID: "EDIST"},
		{Type: "aws_cloudfront_origin_access_control", ID: "EOAC"}, {Type: "aws_cloudfront_function", ID: "shop-router"},
		{Type: "aws_cloudfront_key_value_store", ID: "kvs-1"},
	}
	if !slices.Equal(found, want) {
		t.Errorf("found = %+v", found)
	}
}

func TestFinderIgnoresOtherProjects(t *testing.T) {
	fakeCloud(t, cloudFake{theirs: true})
	found, err := Finder{}.Managed(context.Background(), findTarget)
	if err != nil || len(found) != 0 {
		t.Errorf("found = %+v, %v", found, err)
	}
}

func TestFinderFailsClosed(t *testing.T) {
	fakeCloud(t, cloudFake{failList: true})
	if _, err := (Finder{}).Managed(context.Background(), findTarget); err == nil {
		t.Error("a denied listing reported nothing found")
	}
}

func TestFinderTypesCoverWhatItReports(t *testing.T) {
	fakeCloud(t, cloudFake{bucket: true})
	found, err := Finder{}.Managed(context.Background(), findTarget)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if !slices.Contains(Finder{}.Types(), f.Type) {
			t.Errorf("%s is reported but not listed", f.Type)
		}
	}
}
