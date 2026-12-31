package dto

// Existing media controls supported by a mapped route. The client renders its
// existing controls; this is not a generic form or another model database.
type MediaTaskCapability struct {
	Operations     []string `json:"operations"`
	Options        []string `json:"options"`
	ReferenceKinds []string `json:"reference_kinds"`
	MaxOutputs     int      `json:"max_outputs"`
	PromptMaxChars int      `json:"prompt_max_chars,omitempty"`
	// Mode is the existing route group, e.g. Topaz "precision" or "generative".
	Mode string `json:"mode,omitempty"`
	// OutputFormats lists the result container formats the route can return.
	OutputFormats []string `json:"output_formats,omitempty"`
	// Controls describes the values the selected route's validator accepts for
	// each advertised option. Every key appears in Options.
	Controls map[string]MediaTaskControl `json:"controls,omitempty"`
}

// MediaTaskControl mirrors an existing server-side validation rule. Absent
// fields mean the server does not restrict that aspect itself.
type MediaTaskControl struct {
	Type         string            `json:"type"` // number | integer | string | boolean
	Enum         []any             `json:"enum,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	PreviewURLs  map[string]string `json:"preview_urls,omitempty"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	Step         *float64          `json:"step,omitempty"`
	MaxChars     int               `json:"max_chars,omitempty"`
	Default      any               `json:"default,omitempty"`
	Required     bool              `json:"required,omitempty"`
	Operation    string            `json:"operation,omitempty"`
	VisibleWhen  map[string]any    `json:"visible_when,omitempty"`
	RequiredWhen map[string]any    `json:"required_when,omitempty"`
}
