package awscloud

import (
	"testing"

	"getspin/internal/providertest"
)

func TestReleasesContract(t *testing.T) {
	fakeS3(t)
	providertest.ReleaseStore(t, Releases{}, testSite)
}

func TestPointerContract(t *testing.T) {
	fakeKVS(t)
	providertest.LivePointer(t, Pointer{}, testSite)
}

func TestReleaseDeleteContract(t *testing.T) {
	fakeS3(t)
	providertest.ReleaseDelete(t, Releases{}, testSite)
}
