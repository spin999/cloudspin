package engine_test

import (
	"testing"

	"getspin/internal/domain"
	"getspin/internal/engine"
)

func TestNewCloudTarget(t *testing.T) {
	cfg := domain.Config{
		Project: domain.ProjectConfig{Name: "shop", Framework: domain.FrameworkVite},
		Target:  domain.TargetConfig{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1", Routing: domain.RoutingSPA},
	}
	want := engine.CloudTarget{
		PlanTarget:  domain.PlanTarget{Provider: domain.ProviderAWS, AccountID: "123456789012", Region: "ap-south-1"},
		Project:     "shop",
		Environment: domain.EnvironmentProduction,
		Routing:     domain.RoutingSPA,
		Framework:   domain.FrameworkVite,
	}
	if got := engine.NewCloudTarget(cfg); got != want {
		t.Errorf("NewCloudTarget = %+v, want %+v", got, want)
	}
}

func TestPlanPurposeValid(t *testing.T) {
	for _, p := range []engine.PlanPurpose{engine.PlanToApply, engine.PlanToDestroy} {
		if !p.Valid() {
			t.Errorf("%q is not valid", p)
		}
	}
	for _, p := range []engine.PlanPurpose{"", "import"} {
		if p.Valid() {
			t.Errorf("%q is valid", p)
		}
	}
}
