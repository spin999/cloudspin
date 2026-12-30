package awscloud

import (
	"getspin/internal/domain"
	"getspin/internal/engine"
)

func Adapter() engine.CloudAdapter {
	return engine.CloudAdapter{Provider: domain.ProviderAWS, Services: []string{domain.ServiceS3CloudFront}, Identity: Identity{}, Module: Module{}, Releases: Releases{}, Pointer: Pointer{}, Finder: Finder{}}
}
