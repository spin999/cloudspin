package awscloud

import (
	"context"
	"slices"
	"testing"

	"getspin/internal/domain"
)

func TestReadNothingLive(t *testing.T) {
	fakeKVS(t)
	live, err := Pointer{}.Read(context.Background(), testSite)
	if err != nil || live.ReleaseID != "" || live.Version == "" {
		t.Errorf("Read = %+v, %v", live, err)
	}
}

func TestWriteThenRead(t *testing.T) {
	fakeKVS(t)
	before, err := Pointer{}.Read(context.Background(), testSite)
	if err != nil {
		t.Fatal(err)
	}
	if err := (Pointer{}).Write(context.Background(), testSite, "rel_test01", before.Version); err != nil {
		t.Fatal(err)
	}
	after, err := Pointer{}.Read(context.Background(), testSite)
	if err != nil || after.ReleaseID != "rel_test01" || after.Version == before.Version {
		t.Errorf("Read = %+v, %v (before %+v)", after, err, before)
	}
}

func TestWriteStaleVersion(t *testing.T) {
	fakeKVS(t)
	before, _ := Pointer{}.Read(context.Background(), testSite)
	if err := (Pointer{}).Write(context.Background(), testSite, "rel_test01", before.Version); err != nil {
		t.Fatal(err)
	}
	err := Pointer{}.Write(context.Background(), testSite, "rel_test02", before.Version)
	if got := code(t, err); got != domain.CodeLiveReleaseChanged {
		t.Fatalf("code = %s, want LIVE_RELEASE_CHANGED", got)
	}
	if live, _ := (Pointer{}).Read(context.Background(), testSite); live.ReleaseID != "rel_test01" {
		t.Errorf("live = %s", live.ReleaseID)
	}
}

func TestReadInvalidValue(t *testing.T) {
	f := fakeKVS(t)
	f.set("not-a-release")
	_, err := Pointer{}.Read(context.Background(), testSite)
	if got := code(t, err); got != domain.CodeStateInvalid {
		t.Errorf("code = %s, want STATE_INVALID", got)
	}
}

func TestWriteRefusesInvalidInput(t *testing.T) {
	f := fakeKVS(t)
	if got := code(t, Pointer{}.Write(context.Background(), testSite, "nope", "KV1")); got != domain.CodeInvalidInput {
		t.Errorf("bad id: %s", got)
	}
	if got := code(t, Pointer{}.Write(context.Background(), testSite, "rel_test01", "")); got != domain.CodeInvalidInput {
		t.Errorf("no version: %s", got)
	}
	if calls := f.log(); len(calls) != 0 {
		t.Errorf("calls = %v", calls)
	}
}

func TestReadReadsVersionFirst(t *testing.T) {
	f := fakeKVS(t)
	f.set("rel_test01")
	if _, err := (Pointer{}).Read(context.Background(), testSite); err != nil {
		t.Fatal(err)
	}
	if calls := f.log(); !slices.Equal(calls, []string{"describe", "get"}) {
		t.Errorf("calls = %v", calls)
	}
}

func TestWriteAccessDenied(t *testing.T) {
	f := fakeKVS(t)
	f.deny = true
	if got := code(t, Pointer{}.Write(context.Background(), testSite, "rel_test01", "KV1")); got != domain.CodePermissionDenied {
		t.Errorf("code = %s, want PERMISSION_DENIED", got)
	}
}
