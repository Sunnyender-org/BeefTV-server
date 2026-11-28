package ratio_setting

// Portrait models are separate billing identities, never aliases of a standard
// sale. Returning the family here must not change the request's public model ID.
func SeedancePortraitBase(id string) string {
	switch id {
	case "seedance-2.0-portrait":
		return "seedance-2.0"
	case "seedance-2.5-portrait":
		return "seedance-2.5"
	}
	return ""
}
