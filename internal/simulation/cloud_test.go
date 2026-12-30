package simulation_test

import (
	"testing"

	"getspin/internal/engine"
	"getspin/internal/providertest"
	"getspin/internal/simulation"
)

var site = engine.Site{URL: "https://shop.example.com"}

func TestReleasesContract(t *testing.T) {
	providertest.ReleaseStore(t, simulation.NewReleases(), site)
	providertest.ReleaseDelete(t, simulation.NewReleases(), site)
}

func TestPointerContract(t *testing.T) {
	providertest.LivePointer(t, simulation.NewPointer(), site)
}
