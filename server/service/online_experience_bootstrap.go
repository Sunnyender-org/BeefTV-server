package service

import "github.com/QuantumNous/new-api/dto"

// BuildOnlineExperienceBootstrap returns a fail-closed route decision. A
// capability lookup failure must never promote a user to the new surface.
func BuildOnlineExperienceBootstrap(userID int) (dto.OnlineExperienceBootstrapResponse, error) {
	surface, rolloutVersion := ResolveOnlineExperienceSurface(userID)
	capabilities, err := ResolveOnlineExperienceCapabilities(userID)
	if err != nil {
		return dto.OnlineExperienceBootstrapResponse{
			Surface:        OnlineExperienceSurfaceLegacy,
			RolloutVersion: rolloutVersion,
			Capabilities:   []dto.OnlineExperienceCapability{},
		}, err
	}
	return dto.OnlineExperienceBootstrapResponse{
		Surface:        surface,
		RolloutVersion: rolloutVersion,
		Capabilities:   capabilities,
	}, nil
}
